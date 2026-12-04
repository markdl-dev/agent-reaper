//go:build unix

package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The privacy probe re-executes the running binary; in this package that is
// the test binary, so TestMain serves the child side. No test opens anything
// under the real home directory.
func TestMain(m *testing.M) {
	// A probe child that does not end itself at its limit, standing in for
	// one stuck where even exit cannot complete.
	if d, err := time.ParseDuration(os.Getenv(stuckChildEnv)); err == nil && os.Getenv(probeEnv) != "" {
		time.Sleep(d)
		os.Exit(0)
	}
	if code, ok := ChildMain(); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
}

const stuckChildEnv = "AGENT_REAPER_TEST_STUCK_CHILD"

// openFDs counts this process's open descriptors.
func openFDs(t *testing.T) int {
	t.Helper()
	n := 0
	for fd := 0; fd < 4096; fd++ {
		if _, _, e := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), syscall.F_GETFD, 0); e == 0 {
			n++
		}
	}
	return n
}

// settled waits briefly for transient goroutines (timers, test plumbing) to
// finish and reports whether the count is back at or below want.
func settled(want int) bool {
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > want && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return runtime.NumGoroutine() <= want
}

// reaped reports whether pid no longer exists: not running and not a zombie
// waiting to be collected.
func reaped(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func TestPrivacyProbeOpens(t *testing.T) {
	pid, err := openBounded(context.Background(), t.TempDir(), 5*time.Second)
	if err != nil || pid <= 0 {
		t.Fatalf("open of a readable directory: pid %d err %v", pid, err)
	}
	if !reaped(pid) {
		t.Errorf("helper %d still exists after the probe returned", pid)
	}
}

func TestPrivacyProbeDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "denied")
	if err := os.Mkdir(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	pid, err := openBounded(context.Background(), dir, 5*time.Second)
	if !errors.Is(err, fs.ErrPermission) || errors.Is(err, ErrProbeTimeout) {
		t.Fatalf("denied directory: %v", err)
	}
	if !reaped(pid) {
		t.Errorf("helper %d still exists", pid)
	}
}

func TestPrivacyProbeMissing(t *testing.T) {
	_, err := openBounded(context.Background(), filepath.Join(t.TempDir(), "absent"), 5*time.Second)
	if !errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		t.Fatalf("missing path: %v", err)
	}
}

// An open that never returns (a FIFO with no writer blocks in open(2), like
// the observed privacy-folder open) is stopped at the time limit: the helper
// ends itself at the limit and is reaped before the probe returns, with no
// goroutine or descriptor left.
func TestPrivacyProbeTimeoutStopsAndReapsHelper(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "blocks")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	goroutines, fds := runtime.NumGoroutine(), openFDs(t)
	const limit = 300 * time.Millisecond
	start := time.Now()
	pid, err := openBounded(context.Background(), fifo, limit)
	took := time.Since(start)
	if !errors.Is(err, ErrProbeTimeout) || !strings.Contains(err.Error(), "helper ended itself") {
		t.Fatalf("blocked open: %v", err)
	}
	if took > limit+probeGrace {
		t.Errorf("probe took %s, limit %s + grace %s", took, limit, probeGrace)
	}
	if pid <= 0 || !reaped(pid) {
		t.Errorf("helper %d not reaped after the time limit", pid)
	}
	if !settled(goroutines) {
		t.Errorf("goroutines: %d before, %d after", goroutines, runtime.NumGoroutine())
	}
	if n := openFDs(t); n > fds {
		t.Errorf("descriptors: %d before, %d after", fds, n)
	}
}

// A child that does not end at its limit (here it ignores it; on a host, one
// whose exit cannot complete) never holds doctor: the probe returns at the
// hard bound with no goroutine, thread or descriptor left behind, and without
// waiting for or signalling the child. The child stays a process of its own;
// it ends by itself, and is then collected (here by the test; for the CLI, by
// the system after doctor exits).
func TestPrivacyProbeStuckChildIsLeftBounded(t *testing.T) {
	oldGrace, oldEnv := probeGrace, probeExtraEnv
	probeGrace, probeExtraEnv = 300*time.Millisecond, []string{stuckChildEnv + "=1500ms"}
	t.Cleanup(func() { probeGrace, probeExtraEnv = oldGrace, oldEnv })
	goroutines, fds := runtime.NumGoroutine(), openFDs(t)
	const limit = 100 * time.Millisecond
	start := time.Now()
	pid, err := openBounded(context.Background(), t.TempDir(), limit)
	took := time.Since(start)
	if !errors.Is(err, ErrProbeTimeout) || !strings.Contains(err.Error(), "had not exited") {
		t.Fatalf("stuck child: pid %d err %v", pid, err)
	}
	if took < limit+probeGrace || took > limit+probeGrace+time.Second {
		t.Errorf("probe returned after %s, want the hard bound %s", took, limit+probeGrace)
	}
	if pid <= 0 || reaped(pid) {
		t.Fatalf("child %d should still exist when the probe returns", pid)
	}
	if !settled(goroutines) {
		t.Errorf("goroutines: %d before, %d after", goroutines, runtime.NumGoroutine())
	}
	if n := openFDs(t); n > fds {
		t.Errorf("descriptors: %d before, %d after", fds, n)
	}
	// The child ends on its own; collect it so the test leaves nothing.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var ws syscall.WaitStatus
		if got, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); got == pid || err != nil {
			if err != nil || !ws.Exited() {
				t.Errorf("collecting child %d: %v status %v", pid, err, ws)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d did not end by itself", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The real probes use the bounded child, never an in-process open.
func TestSystemPrivacyProbeIsBounded(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "blocks")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err := System("darwin", "", false).OpenReadOnly(context.Background(), fifo)
	if !errors.Is(err, ErrProbeTimeout) || time.Since(start) > privacyProbeTimeout+probeGrace {
		t.Fatalf("system probe: %v after %s", err, time.Since(start))
	}
}

// A probe child never starts another probe.
func TestPrivacyProbeNestedRefused(t *testing.T) {
	t.Setenv(probeEnv, "/nonexistent")
	pid, err := openBounded(context.Background(), t.TempDir(), time.Second)
	if err == nil || pid != 0 {
		t.Fatalf("nested probe: pid %d err %v", pid, err)
	}
}

// A timed-out check is reported as unknown and unavailable, never as access.
func TestDoctorPrivacyTimeoutIsUnknown(t *testing.T) {
	pr := probes(t, "darwin")
	pr.OpenReadOnly = func(context.Context, string) error {
		return fmt.Errorf("%w after 5s (helper ended itself)", ErrProbeTimeout)
	}
	c := byName(Run(context.Background(), pr))["privacy-protected-folders"]
	if c.Status != Unavailable || !strings.Contains(c.Reason, "Full Disk Access unknown") || !strings.Contains(c.Reason, "timed out") {
		t.Errorf("timeout: %+v", c)
	}
}

// A cancelled caller is not reported as a timeout (access unknown because
// the check ran out of time); the probe still returns at once.
func TestPrivacyProbeCancelledIsNotTimeout(t *testing.T) {
	oldEnv := probeExtraEnv
	probeExtraEnv = []string{stuckChildEnv + "=1s"}
	t.Cleanup(func() { probeExtraEnv = oldEnv })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	pid, err := openBounded(ctx, t.TempDir(), 5*time.Second)
	if err == nil || errors.Is(err, ErrProbeTimeout) || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("cancelled probe: %v after %s", err, time.Since(start))
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		var ws syscall.WaitStatus
		if got, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); got == pid || err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d did not end by itself", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
