package monitor

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func defaults() policy.Thresholds { return policy.Default().Monitor.Thresholds }

func healthy() Sample {
	return Sample{
		Time: fixedNow, Boot: "b", CPUs: 10, Platform: "darwin/arm64",
		Load: Load{Num(1), Num(1), Num(1)}, CPUUse: Num(0.1),
		Memory: Memory{Physical: Num(16e9), Available: Num(8e9), AvailableShare: Num(0.5), Pressure: Cat("normal"),
			Compressed: Num(1e9), Wired: Num(2e9), WiredShare: Num(0.125)},
		Swap:        Swap{Total: Num(4e9), Used: Num(1e9), Swapouts: Num(10)},
		Filesystems: []Filesystem{{Key: "~", Total: Num(1000e9), Free: Num(500e9), Available: Num(500e9), FreeShare: Num(0.5)}},
		OpenFiles:   OpenFiles{Num(100), Num(1000), Num(0.1)},
		KernelZone:  KernelZone{Count: Num(1000), Label: KernelZoneLabel},
	}
}

func byS(obs []alert.Observation) map[string]alert.Observation {
	m := map[string]alert.Observation{}
	for _, o := range obs {
		m[o.Subject] = o
	}
	return m
}

func tier(o alert.Observation) string {
	switch {
	case !o.Readable:
		return "unknown"
	case o.Cond.Crit:
		return "critical"
	case o.Cond.Warn:
		return "warning"
	}
	return "ok"
}

func TestObserveHealthyAllOK(t *testing.T) {
	obs := byS(Observe(healthy(), Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))
	for _, k := range []string{SubjLoad, SubjMemAvail, SubjPressure, SubjSwap, SubjWired, SubjOpenFiles, FSFreeSubject("~")} {
		o, ok := obs[k]
		if !ok || tier(o) != "ok" || !o.Host {
			t.Errorf("%s = %+v present=%v", k, o, ok)
		}
	}
	if _, ok := obs[FSTTFSubject("~")]; ok {
		t.Error("time-to-full observed without history")
	}
}

// FR-018 default rows (host part).
func TestObserveDefaultTable(t *testing.T) {
	type c struct {
		name    string
		mutate  func(*Sample, *Derived)
		subject string
		want    string
	}
	cases := []c{
		{"load warning at 2.0/CPU", func(s *Sample, _ *Derived) { s.Load.M1 = Num(20) }, SubjLoad, "warning"},
		{"load critical at 4.0/CPU", func(s *Sample, _ *Derived) { s.Load.M1 = Num(40) }, SubjLoad, "critical"},
		{"memory warning <10%", func(s *Sample, _ *Derived) { s.Memory.AvailableShare = Num(0.09) }, SubjMemAvail, "warning"},
		{"memory <5% without compressor pressure stays warning", func(s *Sample, _ *Derived) { s.Memory.AvailableShare = Num(0.04) }, SubjMemAvail, "warning"},
		{"memory <5% with compressor >50% critical", func(s *Sample, _ *Derived) {
			s.Memory.AvailableShare, s.Memory.Compressed = Num(0.04), Num(9e9)
		}, SubjMemAvail, "critical"},
		{"kernel pressure critical alerts on its own subject", func(s *Sample, _ *Derived) { s.Memory.Pressure = Cat("critical") }, SubjPressure, "critical"},
		{"pressure warning", func(s *Sample, _ *Derived) { s.Memory.Pressure = Cat("warning") }, SubjPressure, "warning"},
		{"swap high and swap-outs grew", func(s *Sample, d *Derived) { s.Swap.Used = Num(9e9); d.SwapoutsGrew = Cat("yes") }, SubjSwap, "warning"},
		{"swap high and pressure elevated", func(s *Sample, _ *Derived) { s.Swap.Used = Num(9e9); s.Memory.Pressure = Cat("warning") }, SubjSwap, "warning"},
		{"swap high but calm", func(s *Sample, d *Derived) { s.Swap.Used = Num(9e9); d.SwapoutsGrew = Cat("no") }, SubjSwap, "ok"},
		{"swap high, signals unreadable", func(s *Sample, d *Derived) {
			s.Swap.Used = Num(9e9)
			s.Memory.Pressure = Missing("denied")
			d.SwapoutsGrew = NoHistory("x")
		}, SubjSwap, "unknown"},
		{"swap at limit, signals unreadable: ok", func(s *Sample, d *Derived) {
			s.Swap.Used = Num(8e9)
			s.Memory.Pressure = Missing("denied")
			d.SwapoutsGrew = NoHistory("x")
		}, SubjSwap, "ok"},
		{"wired >=50%", func(s *Sample, _ *Derived) { s.Memory.WiredShare = Num(0.5) }, SubjWired, "warning"},
		{"fs free <15%", func(s *Sample, _ *Derived) { s.Filesystems[0].FreeShare = Num(0.14) }, FSFreeSubject("~"), "warning"},
		{"fs free <5%", func(s *Sample, _ *Derived) { s.Filesystems[0].FreeShare = Num(0.04) }, FSFreeSubject("~"), "critical"},
		{"time to full <24h", func(s *Sample, d *Derived) {
			d.Filesystems = []FSDerived{{Key: "~", FillRate: Num(1), TimeToFull: Num((20 * time.Hour).Seconds())}}
		}, FSTTFSubject("~"), "warning"},
		{"time to full <6h", func(s *Sample, d *Derived) {
			d.Filesystems = []FSDerived{{Key: "~", FillRate: Num(1), TimeToFull: Num((5 * time.Hour).Seconds())}}
		}, FSTTFSubject("~"), "critical"},
		{"not filling", func(s *Sample, d *Derived) {
			d.Filesystems = []FSDerived{{Key: "~", FillRate: Num(-1), TimeToFull: Cat(NotFilling)}}
		}, FSTTFSubject("~"), "ok"},
		{"open files >=80%", func(s *Sample, _ *Derived) { s.OpenFiles.Share = Num(0.8) }, SubjOpenFiles, "warning"},
		{"open files >=95%", func(s *Sample, _ *Derived) { s.OpenFiles.Share = Num(0.96) }, SubjOpenFiles, "critical"},
		{"absolute free bytes warning", func(s *Sample, _ *Derived) {
			w := int64(600e9)
			s.Filesystems[0].FreeBytesWarning = &w
		}, FSFreeSubject("~"), "warning"},
		{"unreadable load", func(s *Sample, _ *Derived) { s.Load.M1 = Missing("x") }, SubjLoad, "unknown"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, d := healthy(), Derived{SwapoutsGrew: Cat("no")}
			tc.mutate(&s, &d)
			o, ok := byS(Observe(s, d, defaults(), 0.1))[tc.subject]
			if !ok || tier(o) != tc.want {
				t.Fatalf("%s = %s (%+v), want %s", tc.subject, tier(o), o, tc.want)
			}
		})
	}
}

func TestObserveFillRateSubjectOnlyWhenConfigured(t *testing.T) {
	s, d := healthy(), Derived{SwapoutsGrew: Cat("no"), Filesystems: []FSDerived{{Key: "~", FillRate: Num(4e6), TimeToFull: Num(1e9)}}}
	if _, ok := byS(Observe(s, d, defaults(), 0.1))[FSRateSubject("~")]; ok {
		t.Fatal("fs.rate observed without fill_rate_warning")
	}
	w := int64(10e9) // 10 GB/h; 4 MB/s = 14.4 GB/h
	s.Filesystems[0].FillRateWarning = &w
	if o := byS(Observe(s, d, defaults(), 0.1))[FSRateSubject("~")]; tier(o) != "warning" {
		t.Fatalf("fs.rate = %+v", o)
	}
}

// Not-applicable metrics (Linux) are not observed and never affect overall.
func TestObserveLinuxNotApplicable(t *testing.T) {
	s := healthy()
	notApplicableLinux(&s.Memory)
	obs := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))
	for _, k := range []string{SubjPressure, SubjWired} {
		if _, ok := obs[k]; ok {
			t.Errorf("%s observed on Linux", k)
		}
	}
	if o := obs[SubjMemAvail]; tier(o) != "ok" {
		t.Fatalf("memory = %+v", o)
	}
	st, _ := alert.Evaluate(alert.Params{ClearSamples: 2, Cooldown: time.Hour, MaxGap: 5 * time.Minute}, alert.State{},
		Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1), alert.Clock{Now: fixedNow, Boot: "b"})
	if got := alert.Overall(st); got != "ok" {
		t.Fatalf("overall on Linux = %s", got)
	}
}

// Review pass 2: a configured filesystem equal to home merges into "~".
func TestFSTargetsHomeMerged(t *testing.T) {
	pol, err := policy.Parse([]byte("version = 1\n[[monitor.filesystem]]\npath = \"~/\"\nfree_bytes_warning = 2097152\n[[monitor.filesystem]]\npath = \"/Volumes/X\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	pol.ExpandHome("/Users/u")
	ts := FSTargets(pol, "/Users/u")
	if len(ts) != 2 || ts[0].Key != "~" || ts[0].FreeBytesWarning == nil || *ts[0].FreeBytesWarning != 2097152 || ts[1].Key != "/Volumes/X" {
		t.Fatalf("targets = %+v", ts)
	}
}

// Review pass 3 (P1): an unreadable host metric without an alert rule still
// makes the overall state unknown.
func TestObserveNonAlertMetricUnknown(t *testing.T) {
	s := healthy()
	s.CPUUse = Missing("iostat: permission denied")
	obs := Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1)
	if o := byS(obs)[SubjHostMetrics]; o.Readable || !strings.Contains(o.Reason, "cpu_use") {
		t.Fatalf("host.metrics = %+v", o)
	}
	st, _ := alert.Evaluate(alert.Params{ClearSamples: 2, Cooldown: time.Hour, MaxGap: 5 * time.Minute}, alert.State{}, obs, alert.Clock{Now: fixedNow, Boot: "b"})
	if got := alert.Overall(st); got != "unknown" {
		t.Fatalf("overall = %s, want unknown", got)
	}
	s.CPUUse = Num(0.1)
	if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[SubjHostMetrics]; !o.Readable {
		t.Fatalf("host.metrics with all readable = %+v", o)
	}
}

// Review pass 3: an unavailable fill rate keeps the fs.rate subject (unknown).
func TestObserveFSRateUnavailable(t *testing.T) {
	s := healthy()
	w := int64(10e9)
	s.Filesystems[0].FillRateWarning = &w
	d := Derived{SwapoutsGrew: Cat("no"), Filesystems: []FSDerived{{Key: "~", FillRate: Missing("filesystem unavailable"), TimeToFull: Missing("filesystem unavailable")}}}
	if o, ok := byS(Observe(s, d, defaults(), 0.1))[FSRateSubject("~")]; !ok || o.Readable {
		t.Fatalf("fs.rate = %+v present=%v", o, ok)
	}
	d.Filesystems[0].FillRate = NoHistory("x")
	if _, ok := byS(Observe(s, d, defaults(), 0.1))[FSRateSubject("~")]; ok {
		t.Fatal("fs.rate observed without history")
	}
}

// Review pass 3: above the swap limit, one unknown signal and one calm signal
// cannot prove the OR condition false.
func TestObserveSwapOneSignalUnknown(t *testing.T) {
	s := healthy()
	s.Swap.Used = Num(9e9)
	if o := byS(Observe(s, Derived{SwapoutsGrew: NoHistory("x")}, defaults(), 0.1))[SubjSwap]; o.Readable {
		t.Fatalf("pressure normal, swap-outs unknown = %+v, want unknown", o)
	}
	s.Memory.Pressure = Missing("denied")
	if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[SubjSwap]; o.Readable {
		t.Fatalf("pressure unknown, swap-outs calm = %+v, want unknown", o)
	}
}

// Review pass 3: an absolute trigger reports bytes against byte thresholds.
func TestObserveAbsoluteTriggerReportsBytes(t *testing.T) {
	s := healthy()
	w, c := int64(600e9), int64(100e9)
	s.Filesystems[0].FreeBytesWarning, s.Filesystems[0].FreeBytesCritical = &w, &c
	o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[FSFreeSubject("~")]
	if !o.Cond.Warn || o.Value != 500e9 || o.WarnThreshold != 600e9 || o.CritThreshold != 100e9 {
		t.Fatalf("observation = %+v", o)
	}
}

// Review pass 3: distinct paths that redact alike stay distinct targets.
func TestFSTargetsRedactionCollision(t *testing.T) {
	a := "/mnt/ghp_" + "Zx9Kq2LmN8pR4sT6vW1yB3dF5hJ7kM0nQ2rS"
	b := "/mnt/ghp_" + "Ab9Kq2LmN8pR4sT6vW1yB3dF5hJ7kM0nQ2rS"
	pol, err := policy.Parse([]byte("version = 1\n[[monitor.filesystem]]\npath = \"" + a + "\"\n[[monitor.filesystem]]\npath = \"" + b + "\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	ts := FSTargets(pol, "/Users/u")
	if len(ts) != 3 || ts[1].Path != a || ts[2].Path != b || ts[1].Key == ts[2].Key || strings.Contains(ts[1].Key+ts[2].Key, "Zx9K") {
		t.Fatalf("targets = %+v", ts)
	}
}

// Review pass 19: a zero swap threshold recovers at zero use.
func TestZeroSwapThresholdRecovers(t *testing.T) {
	th := defaults()
	th.SwapUsedShare = 0
	s := healthy()
	s.Swap.Used = Num(0)
	if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, th, 0.1))[SubjSwap]; !o.Cond.WarnClear || o.Cond.Warn {
		t.Fatalf("zero use with zero limit = %+v", o.Cond)
	}
}

// Pass 21/22 (decision-21): kernel pressure is not part of memory.available;
// it alerts on memory.pressure only.
func TestPressureOnlyOnPressureSubject(t *testing.T) {
	s := healthy()
	s.Memory.Pressure = Cat("critical")
	obs := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))
	if tier(obs[SubjMemAvail]) != "ok" || tier(obs[SubjPressure]) != "critical" {
		t.Fatalf("available = %s, pressure = %s", tier(obs[SubjMemAvail]), tier(obs[SubjPressure]))
	}
	s.Memory.Pressure = Missing("operation not permitted")
	if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[SubjMemAvail]; !o.Cond.WarnClear {
		t.Fatalf("available with unknown pressure = %+v (pressure is not a component)", o.Cond)
	}
}

// Pass 20/21: compressed memory must strictly exceed the share.
func TestCompressedStrict(t *testing.T) {
	s := healthy()
	s.Memory.AvailableShare = Num(0.04)
	s.Memory.Compressed = Num(8e9) // exactly 50% of 16e9
	if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[SubjMemAvail]; tier(o) != "warning" {
		t.Fatalf("compressed exactly 50%% = %s, want warning", tier(o))
	}
}

// Fresh-cycle pass 2: swap recovery is monotonic in usage — calm signals clear
// a warning just under the limit as they do just over it.
func TestSwapRecoveryMonotonic(t *testing.T) {
	for _, used := range []float64{7.84e9, 8.16e9} { // 49% and 51% of 16e9
		s := healthy()
		s.Swap.Used = Num(used)
		if o := byS(Observe(s, Derived{SwapoutsGrew: Cat("no")}, defaults(), 0.1))[SubjSwap]; !o.Cond.WarnClear || o.Cond.Warn {
			t.Errorf("used %.0f with calm signals = %+v, want clear", used, o.Cond)
		}
	}
}
