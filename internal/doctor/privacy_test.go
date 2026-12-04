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
	if code, ok := ChildMain(); ok {
		os.Exit(code)
	}
	os.Exit(m.Run())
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
// is killed and reaped before the probe returns, and no goroutine is left.
func TestPrivacyProbeTimeoutStopsAndReapsHelper(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "blocks")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	before := runtime.NumGoroutine()
	const limit = 300 * time.Millisecond
	start := time.Now()
	pid, err := openBounded(context.Background(), fifo, limit)
	took := time.Since(start)
	if !errors.Is(err, ErrProbeTimeout) {
		t.Fatalf("blocked open: %v", err)
	}
	if took > limit+2*time.Second {
		t.Errorf("probe took %s, limit %s", took, limit)
	}
	if pid <= 0 || !reaped(pid) {
		t.Errorf("helper %d not reaped after the time limit", pid)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Errorf("goroutines: %d before, %d after", before, n)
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
	if !errors.Is(err, ErrProbeTimeout) || time.Since(start) > privacyProbeTimeout+3*time.Second {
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
		return fmt.Errorf("%w after 3s (helper stopped)", ErrProbeTimeout)
	}
	c := byName(Run(context.Background(), pr))["privacy-protected-folders"]
	if c.Status != Unavailable || !strings.Contains(c.Reason, "Full Disk Access unknown") || !strings.Contains(c.Reason, "timed out") {
		t.Errorf("timeout: %+v", c)
	}
}
