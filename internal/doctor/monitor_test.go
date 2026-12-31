package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func snapshotTree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		fi, _ := d.Info()
		line := p + " " + fi.Mode().String()
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			s := sha256.Sum256(b)
			line += " " + hex.EncodeToString(s[:])
		}
		lines = append(lines, line)
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func monitorSample() monitor.Sample {
	s := monitor.Sample{Platform: "darwin", CPUs: 4,
		Load:   monitor.Load{M1: monitor.Num(1), M5: monitor.Num(1), M15: monitor.Num(1)},
		CPUUse: monitor.Missing("iostat: permission denied"),
		Memory: monitor.Memory{Physical: monitor.Num(1), Available: monitor.Num(1), AvailableShare: monitor.Num(1), Pressure: monitor.Cat("normal"),
			Compressed: monitor.Num(1), Wired: monitor.Num(1), WiredShare: monitor.Num(1)},
		Swap:      monitor.Swap{Total: monitor.Num(1), Used: monitor.Num(1), Swapouts: monitor.Num(1)},
		OpenFiles: monitor.OpenFiles{Used: monitor.Num(1), Limit: monitor.Num(1), Share: monitor.Num(1)},
	}
	return s
}

// T027 — monitoring checks report availability with reasons and write
// nothing (spec 003 FR-001, FR-042).
func TestDoctorMonitorChecks(t *testing.T) {
	pr := probes(t, "darwin")
	sd := filepath.Join(t.TempDir(), "state")
	os.Mkdir(sd, 0o700)
	pr.StateDir = sd
	pr.MonitorSample = func(context.Context) monitor.Sample { return monitorSample() }
	pr.Stat = func(p string) (fs.FileInfo, error) {
		if p == "/usr/bin/vm_stat" || p == "/usr/bin/zprint" {
			return fakeInfo{mode: 0o755}, nil
		}
		return nil, fs.ErrNotExist
	}
	before := snapshotTree(t, sd)
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-metrics"]; c.Status != Partial || !strings.Contains(c.Reason, "cpu_use") {
		t.Fatalf("monitor-metrics = %+v", c)
	}
	if c := m["monitor-metric:cpu_use"]; c.Status != Unavailable || !strings.Contains(c.Reason, "permission denied") {
		t.Fatalf("monitor-metric:cpu_use = %+v", c)
	}
	// The trusted-helper allowlist exists only in darwin builds.
	if runtime.GOOS == "darwin" && (m["monitor-helper:vm_stat"].Status != Available || m["monitor-helper:iostat"].Status != Unavailable) {
		t.Fatalf("helpers = %+v / %+v", m["monitor-helper:vm_stat"], m["monitor-helper:iostat"])
	}
	// FR-042: the kernel-zone helper has its own check at its fixed path.
	if c := m["monitor-helper:zprint"]; runtime.GOOS == "darwin" && (c.Status != Available || !strings.Contains(c.Reason, "/usr/bin/zprint")) {
		t.Fatalf("monitor-helper:zprint = %+v", c)
	}
	if c := m["monitor-history"]; c.Status != Available || !strings.Contains(c.Reason, "no history recorded yet") {
		t.Fatalf("monitor-history = %+v", c)
	}
	if snapshotTree(t, sd) != before {
		t.Fatal("doctor changed the state directory")
	}
	if _, err := os.Lstat(filepath.Join(sd, "samples")); !os.IsNotExist(err) {
		t.Fatal("doctor created the history directory")
	}
	// A symlinked history directory is reported, not followed.
	os.Symlink(t.TempDir(), filepath.Join(sd, "samples"))
	m = byName(Run(context.Background(), pr))
	if c := m["monitor-history"]; c.Status != Unavailable || !strings.Contains(c.Reason, "symbolic") {
		t.Fatalf("symlinked history = %+v", c)
	}
}

func TestLossHistoryDamageAcrossMidnight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Advance the synthetic clock to 00:20 UTC.
		midnight := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		time.Sleep(time.Until(midnight.Add(20 * time.Minute)))
		now := time.Now().UTC()
		sd, err := state.Open(filepath.Join(t.TempDir(), "state"), true)
		if err != nil {
			t.Fatal(err)
		}
		p := policy.Default()
		p.Monitor.RateWindow, p.Monitor.Persistence, p.Monitor.MaxGap = 5*time.Minute, 5*time.Minute, 5*time.Minute
		r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Window: monitor.HistoryWindow(p),
			Interval: time.Minute, Retention: 48 * time.Hour, Cap: 64 << 20}
		s := monitorSample()
		s.Boot = "fixture"
		eval := func(s monitor.Sample, h monitor.HistoryView) monitor.View {
			return monitor.Evaluate(p, s, h, r.Interval)
		}
		previous := now.Add(-25 * time.Minute)
		for _, at := range []time.Time{previous, now.Add(-5 * time.Minute)} {
			s.Time = at
			if res := r.Record(s, eval); !res.Recorded {
				t.Fatal(res.Reason)
			}
		}
		// Damage yesterday's segment after today's valid record is in place.
		path := filepath.Join(sd.Path, history.DirName, "s-"+previous.Format("20060102")+"-0001.jsonl")
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.WriteString("{broken}\n")
		if closeErr := f.Close(); err != nil || closeErr != nil {
			t.Fatal(err, closeErr)
		}
		before := snapshotTree(t, sd.Path)
		s.Time = now
		if res := r.Record(s, eval); res.Recorded || !strings.Contains(res.Reason, "1 damaged or invalid") {
			t.Errorf("watch recorded=%v reason=%q", res.Recorded, res.Reason)
		}
		c := monitor.HostCollector{Budget: time.Second, Src: monitor.Sources{
			GOOS: "linux", Now: time.Now, CPUs: func() int { return 1 },
			ReadFile: func(string) ([]byte, error) { return nil, fs.ErrNotExist },
			Sleep:    func(context.Context, time.Duration) error { return nil },
		}}
		h := monitor.Status(t.Context(), p, &c, sd.Path).History
		if !h.Available || h.Damaged+h.Skipped != 1 || len(h.Samples) != 1 || !h.Samples[0].Time.Equal(now.Add(-5*time.Minute)) {
			t.Errorf("status history = %+v", h)
		}
		var status, reason string
		monitorCapabilities(t.Context(), Probes{HistoryWindow: r.Window}, func(name, value, why string) {
			if name == "monitor-history" {
				status, reason = value, why
			}
		}, sd.Path)
		if status != Unavailable || !strings.Contains(reason, "1 damaged or invalid") {
			t.Errorf("doctor monitor-history = %q %q", status, reason)
		}
		if snapshotTree(t, sd.Path) != before {
			t.Fatal("refused recording or diagnostics changed history")
		}
	})
}

func TestDoctorMonitorAllAvailable(t *testing.T) {
	pr := probes(t, "linux")
	pr.MonitorSample = func(context.Context) monitor.Sample {
		s := monitorSample()
		s.Platform, s.CPUUse, s.Boot = "linux", monitor.Num(0.1), "boot-1"
		s.Memory.Pressure = monitor.NA("not available on Linux")
		return s
	}
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-metrics"]; c.Status != Available {
		t.Fatalf("monitor-metrics = %+v", c)
	}
	if c := m["monitor-metric:memory.pressure"]; c.Status != Unavailable || !strings.Contains(c.Reason, "not applicable") {
		t.Fatalf("not-applicable metric = %+v", c)
	}
	if _, ok := m["monitor-helper:vm_stat"]; ok {
		t.Fatal("darwin helper reported on linux")
	}
}

// Review pass 3: doctor verifies segments, not only the directory.
func TestDoctorMonitorHistoryVerifiesSegments(t *testing.T) {
	pr := probes(t, "darwin")
	sd := filepath.Join(t.TempDir(), "state")
	os.Mkdir(sd, 0o700)
	os.Mkdir(filepath.Join(sd, "samples"), 0o700)
	os.Symlink(filepath.Join(t.TempDir(), "x"), filepath.Join(sd, "samples", "s-20261129-0001.jsonl"))
	pr.StateDir = sd
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-history"]; c.Status != Unavailable || !strings.Contains(c.Reason, "s-20261129-0001.jsonl") {
		t.Fatalf("monitor-history = %+v", c)
	}
}

// Review pass 15: a missing boot identity is reported (watch cannot record).
func TestDoctorReportsMissingBoot(t *testing.T) {
	pr := probes(t, "linux")
	pr.MonitorSample = func(context.Context) monitor.Sample {
		s := monitorSample()
		s.CPUUse = monitor.Num(0.1)
		return s // Boot empty
	}
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-metrics"]; c.Status != Partial || !strings.Contains(c.Reason, "boot") {
		t.Fatalf("monitor-metrics = %+v", c)
	}
}

// Review pass 19: doctor validates the state directory before probing
// history, and uses the current time as the future-record cutoff.
func TestDoctorHistoryChecksMatchWatch(t *testing.T) {
	pr := probes(t, "linux")
	sd := filepath.Join(t.TempDir(), "state")
	os.Mkdir(sd, 0o755)
	os.Chmod(sd, 0o755)
	pr.StateDir = sd
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-history"]; c.Status != Unavailable || !strings.Contains(c.Reason, "state directory unusable") {
		t.Fatalf("0755 state dir: monitor-history = %+v", c)
	}
}
