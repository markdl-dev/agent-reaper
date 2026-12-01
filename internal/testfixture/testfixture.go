// Package testfixture builds and manages disposable fixture processes for
// agent-reaper's own tests. It only ever signals processes it started itself,
// and only after confirming their recorded start time is unchanged.
package testfixture

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

var (
	buildOnce sync.Once
	buildDir  string
	buildPath string
	buildErr  error
)

// Binary builds the fixture helper once per test process and returns its path.
func Binary(t testing.TB) string {
	t.Helper()
	buildOnce.Do(func() {
		buildDir, buildErr = os.MkdirTemp("", "agent-reaper-fixture-")
		if buildErr != nil {
			return
		}
		buildPath = filepath.Join(buildDir, "fixture")
		cmd := exec.Command("go", "build", "-o", buildPath, "github.com/markdl-dev/agent-reaper/internal/testfixture/fixture")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = &buildError{err: err, out: string(out)}
		}
	})
	if buildErr != nil {
		t.Fatalf("build fixture: %v", buildErr)
	}
	return buildPath
}

type buildError struct {
	err error
	out string
}

func (b *buildError) Error() string { return b.err.Error() + ": " + b.out }

// CopyAs copies the fixture binary into dir under the given basename, so tests
// can exercise executable-name recognition with a task-owned binary.
func CopyAs(t testing.TB, dir, name string) string {
	t.Helper()
	src := Binary(t)
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, name)
	if err := os.WriteFile(dst, b, 0o700); err != nil {
		t.Fatal(err)
	}
	return dst
}

// CleanEnv returns a minimal environment free of harness markers, plus extras.
func CleanEnv(extra ...string) []string {
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME"), "XPC_SERVICE_NAME=0"}
	return append(env, extra...)
}

// Fixture is a started fixture process.
type Fixture struct {
	PID   int
	Start time.Time
}

// Start launches exe with args/env and registers cleanup. Stdio goes to /dev/null.
func Start(t testing.TB, exe string, env []string, args ...string) *Fixture {
	t.Helper()
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f := &Fixture{PID: cmd.Process.Pid}
	f.Start = startTime(t, f.PID)
	go func() { _ = cmd.Wait() }() // reap
	t.Cleanup(func() { f.StopTree(t) })
	return f
}

// Orphan starts `exe orphan --child mode` and returns the detached child after
// its launcher has exited.
func Orphan(t testing.TB, exe string, env []string, childMode string, decoys ...string) *Fixture {
	t.Helper()
	return OrphanWith(t, exe, env, childMode, nil, decoys...)
}

// OrphanWith is Orphan with extra flags for the child (for example
// "--siglog=<path>" or "--rss-mib=128").
func OrphanWith(t testing.TB, exe string, env []string, childMode string, childArgs []string, decoys ...string) *Fixture {
	t.Helper()
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	args := []string{"orphan", "--pidfile", pidfile, "--child", childMode, "--ttl", "120s"}
	for _, a := range childArgs {
		args = append(args, "--child-arg", a)
	}
	args = append(append(args, "--"), decoys...)
	cmd := exec.Command(exe, args...)
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		t.Fatalf("orphan launcher: %v", err)
	}
	pid := readPID(t, pidfile)
	f := &Fixture{PID: pid, Start: startTime(t, pid)}
	t.Cleanup(func() { f.StopTree(t) })
	waitFor(t, func() bool {
		s := snapshot(t)
		p := s.Processes[pid]
		return p != nil && p.PPID != os.Getpid() && p.PPID != cmd.Process.Pid
	})
	return f
}

// Parent starts `exe parent --child mode` (parent stays alive) and returns
// (parent, child).
func Parent(t testing.TB, exe string, env []string, childMode string) (*Fixture, *Fixture) {
	t.Helper()
	return ParentWithChild(t, exe, "", env, childMode)
}

// ParentWithChild is Parent with a different executable for the child, so a
// parent named like a harness session can own a plain worker child.
func ParentWithChild(t testing.TB, exe, childExe string, env []string, childMode string) (*Fixture, *Fixture) {
	t.Helper()
	pidfile := filepath.Join(t.TempDir(), "child.pid")
	args := []string{"parent", "--pidfile", pidfile, "--child", childMode, "--ttl", "120s"}
	if childExe != "" {
		args = append(args, "--child-exe", childExe)
	}
	par := Start(t, exe, env, args...)
	pid := readPID(t, pidfile)
	child := &Fixture{PID: pid, Start: startTime(t, pid)}
	t.Cleanup(func() { child.Stop(t) })
	return par, child
}

// Stop sends SIGKILL to the fixture if, and only if, it is still the same process.
func (f *Fixture) Stop(t testing.TB) {
	if f == nil || f.PID <= 1 {
		return
	}
	if st, ok := lookupStart(f.PID); ok && st.Equal(f.Start) {
		_ = syscall.Kill(f.PID, syscall.SIGKILL)
	}
}

// StopTree stops the fixture and its descendants. It first confirms the root
// is still the same process (pid and start time); if the root exited or its pid
// was reused, nothing is signalled (fixtures self-exit via their TTL). Each
// descendant must have started after the root and is identity-checked again by
// Stop immediately before its signal.
func (f *Fixture) StopTree(t testing.TB) {
	if f == nil || f.PID <= 1 {
		return
	}
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		return
	}
	root := s.Processes[f.PID]
	if root == nil || !root.StartTime.Equal(f.Start) {
		return
	}
	for _, d := range s.Descendants(f.PID) {
		if d.StartTime.Before(f.Start) {
			continue
		}
		dd := &Fixture{PID: d.PID, Start: d.StartTime}
		dd.Stop(t)
	}
	f.Stop(t)
}

// SignalLog returns the signal names a fixture started with --siglog=path has
// recorded so far (empty when none or the file does not exist yet).
func SignalLog(t testing.TB, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// WaitReady waits until a files/alloc fixture started with --ready=path holds
// its resources.
func WaitReady(t testing.TB, path string) {
	t.Helper()
	waitFor(t, func() bool {
		_, err := os.Stat(path)
		return err == nil
	})
}

// Alive reports whether the fixture is still the same running process.
func (f *Fixture) Alive() bool {
	st, ok := lookupStart(f.PID)
	return ok && st.Equal(f.Start)
}

func readPID(t testing.TB, path string) int {
	t.Helper()
	var pid int
	waitFor(t, func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 1
	})
	return pid
}

func startTime(t testing.TB, pid int) time.Time {
	t.Helper()
	var st time.Time
	waitFor(t, func() bool {
		var ok bool
		st, ok = lookupStart(pid)
		return ok
	})
	return st
}

func lookupStart(pid int) (time.Time, bool) {
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		return time.Time{}, false
	}
	p := s.Processes[pid]
	if p == nil {
		return time.Time{}, false
	}
	return p.StartTime, true
}

func snapshot(t testing.TB) *proc.Snapshot {
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func waitFor(t testing.TB, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("condition not met within 10s (%s)", runtime.GOOS)
}

// term sends SIGTERM to the fixture only if it is still the same process. It
// is unexported: only this package's own tests use it.
func (f *Fixture) term(t testing.TB) {
	t.Helper()
	if f == nil || f.PID <= 1 {
		return
	}
	if st, ok := lookupStart(f.PID); ok && st.Equal(f.Start) {
		_ = syscall.Kill(f.PID, syscall.SIGTERM)
	}
}
