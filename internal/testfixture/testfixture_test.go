package testfixture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

func live(t *testing.T, f *Fixture) bool {
	t.Helper()
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := s.Processes[f.PID]
	return p != nil && p.StartTime.Equal(f.Start) && p.State != proc.StateZombie
}

// A fixture whose recorded identity no longer matches (simulated pid reuse)
// must not cause any signal to the live process or its descendants.
func TestStopTreeRefusesMismatchedRoot(t *testing.T) {
	exe := Binary(t)
	par, child := Parent(t, exe, CleanEnv(), "sleep")
	stale := &Fixture{PID: par.PID, Start: par.Start.Add(-time.Hour)}
	stale.StopTree(t)
	time.Sleep(200 * time.Millisecond)
	if !live(t, par) || !live(t, child) {
		t.Fatal("StopTree signalled a process whose identity did not match")
	}
	par.StopTree(t)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (live(t, par) || live(t, child)) {
		time.Sleep(50 * time.Millisecond)
	}
	if live(t, par) || live(t, child) {
		t.Fatal("matching StopTree did not stop the fixture tree")
	}
}

// A --siglog fixture records each catchable signal before acting on it.
func TestSignalLogRecordsTerm(t *testing.T) {
	exe := Binary(t)
	log := t.TempDir() + "/sig.log"
	f := Start(t, exe, CleanEnv(), "log-signals", "--siglog", log, "--ttl", "60s")
	if got := SignalLog(t, log); len(got) != 0 {
		t.Fatalf("fresh fixture logged %v", got)
	}
	time.Sleep(200 * time.Millisecond) // let the handler install
	f.term(t)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && live(t, f) {
		time.Sleep(50 * time.Millisecond)
	}
	if live(t, f) {
		t.Fatal("log-signals fixture survived TERM")
	}
	if got := SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("signal log = %v, want [TERM]", got)
	}
}

func TestOrphanWithPassesChildArgs(t *testing.T) {
	exe := Binary(t)
	log := t.TempDir() + "/sig.log"
	o := OrphanWith(t, exe, CleanEnv(), "log-signals", []string{"--siglog=" + log})
	time.Sleep(200 * time.Millisecond)
	o.term(t)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(SignalLog(t, log)) == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if got := SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("child signal log = %v, want [TERM]", got)
	}
}

func procOf(t *testing.T, pid int) *proc.Process {
	t.Helper()
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s.Processes[pid]
}

// exec-on replaces its program in place: same pid and start time, new image.
func TestExecOnReplacesImage(t *testing.T) {
	dir := t.TempDir()
	exe := CopyAs(t, dir, "fixture-a")
	other := CopyAs(t, dir, "fixture-b")
	trig := filepath.Join(dir, "go")
	f := Start(t, exe, CleanEnv(), "exec-on", "--trigger", trig, "--exec-as", other, "--ttl", "60s")
	before := procOf(t, f.PID)
	if before == nil || !strings.HasSuffix(before.Executable, "fixture-a") {
		t.Fatalf("before = %+v", before)
	}
	if err := os.WriteFile(trig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var after *proc.Process
	for time.Now().Before(deadline) {
		if after = procOf(t, f.PID); after != nil && strings.HasSuffix(after.Executable, "fixture-b") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if after == nil || !strings.HasSuffix(after.Executable, "fixture-b") || !after.StartTime.Equal(before.StartTime) {
		t.Fatalf("exec-in-place: before=%v after=%v", before.Identity, after)
	}
}

func TestIgnoreTermSurvives(t *testing.T) {
	exe := Binary(t)
	log := filepath.Join(t.TempDir(), "sig.log")
	f := Start(t, exe, CleanEnv(), "ignore-term", "--siglog", log, "--ttl", "60s")
	time.Sleep(200 * time.Millisecond)
	f.term(t)
	time.Sleep(300 * time.Millisecond)
	if !live(t, f) {
		t.Fatal("ignore-term fixture exited on TERM")
	}
	if got := SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("log = %v", got)
	}
}

func TestForkOnSpawnsChild(t *testing.T) {
	exe := Binary(t)
	trig := filepath.Join(t.TempDir(), "go")
	f := Start(t, exe, CleanEnv(), "fork-on", "--trigger", trig, "--ttl", "60s")
	if err := os.WriteFile(trig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s, _ := proc.NewCollector().Collect(context.Background(), proc.Options{})
		if len(s.Children(f.PID)) > 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("fork-on did not spawn a child")
}

// files N holds N open descriptors on (unlinked) temporary files until
// signalled, and logs signals with --siglog.
func TestFilesModeHoldsDescriptors(t *testing.T) {
	exe := Binary(t)
	dir := t.TempDir()
	log, ready := filepath.Join(dir, "sig.log"), filepath.Join(dir, "ready")
	f := Start(t, exe, CleanEnv(), "files", "--n", "40", "--ready", ready, "--siglog", log, "--ttl", "60s")
	WaitReady(t, ready)
	n, ok := proc.OpenFiles(context.Background(), []int{f.PID})[f.PID]
	if !ok || n < 40 {
		t.Fatalf("open files = %d (measured %v), want >= 40", n, ok)
	}
	f.term(t)
	waitFor(t, func() bool { return !live(t, f) })
	if got := SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("signal log = %v, want [TERM]", got)
	}
}

// alloc N touches N MiB of resident memory until signalled.
func TestAllocModeHoldsMemory(t *testing.T) {
	exe := Binary(t)
	dir := t.TempDir()
	log, ready := filepath.Join(dir, "sig.log"), filepath.Join(dir, "ready")
	f := Start(t, exe, CleanEnv(), "alloc", "--n", "96", "--ready", ready, "--siglog", log, "--ttl", "60s")
	WaitReady(t, ready)
	p := procOf(t, f.PID)
	if p == nil || p.RSSKiB == nil || *p.RSSKiB < 96*1024 {
		t.Fatalf("alloc fixture rss = %+v, want >= 96 MiB", p)
	}
	f.term(t)
	waitFor(t, func() bool { return !live(t, f) })
	if got := SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("signal log = %v, want [TERM]", got)
	}
}
