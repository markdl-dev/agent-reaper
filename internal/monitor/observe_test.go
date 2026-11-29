package monitor

import (
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func defaults() policy.Thresholds { return policy.Default().Monitor.Thresholds }

func healthy() Sample {
	return Sample{
		Time: fixedNow, Boot: "b", CPUs: 10,
		Load: Load{Num(1), Num(1), Num(1)},
		Memory: Memory{Physical: Num(16e9), Available: Num(8e9), AvailableShare: Num(0.5), Pressure: Cat("normal"),
			Compressed: Num(1e9), Wired: Num(2e9), WiredShare: Num(0.125)},
		Swap:        Swap{Total: Num(4e9), Used: Num(1e9), Swapouts: Num(10)},
		Filesystems: []Filesystem{{Key: "~", Total: Num(1000e9), Free: Num(500e9), Available: Num(500e9), FreeShare: Num(0.5)}},
		OpenFiles:   OpenFiles{Num(100), Num(1000), Num(0.1)},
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
		{"memory critical by kernel pressure", func(s *Sample, _ *Derived) { s.Memory.Pressure = Cat("critical") }, SubjMemAvail, "critical"},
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
