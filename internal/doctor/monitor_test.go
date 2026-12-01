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

	"github.com/markdl-dev/agent-reaper/internal/monitor"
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
