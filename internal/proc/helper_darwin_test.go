//go:build darwin

package proc

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Pass 5: helpers run only from fixed absolute system paths.
func TestHelpersUseTrustedPaths(t *testing.T) {
	for name, p := range trustedHelpers {
		if !filepath.IsAbs(p) {
			t.Errorf("%s: %s is not absolute", name, p)
		}
	}
	t.Setenv("PATH", t.TempDir()) // a PATH without ps/launchctl must not matter
	if _, err := runHelper(context.Background(), "ps", "-axo", "pid="); err != nil {
		t.Errorf("ps via trusted path failed: %v", err)
	}
	if _, err := runHelper(context.Background(), "sh", "-c", "true"); err == nil {
		t.Error("non-allowlisted helper must be refused")
	}
}

func TestRunTrustedHelperMonitoringAllowlist(t *testing.T) {
	for name, want := range map[string]string{"vm_stat": "/usr/bin/vm_stat", "iostat": "/usr/sbin/iostat", "zprint": "/usr/bin/zprint"} {
		if p, ok := TrustedHelper(name); !ok || p != want {
			t.Errorf("TrustedHelper(%q) = %q, %v; want %q", name, p, ok, want)
		}
	}
	if _, err := RunTrustedHelper(context.Background(), "sh", time.Second, 1024, "-c", "true"); err == nil ||
		!strings.Contains(err.Error(), "not allowlisted") {
		t.Fatalf("non-allowlisted helper: err = %v", err)
	}
}

func TestRunTrustedHelperBounds(t *testing.T) {
	out, err := RunTrustedHelper(context.Background(), "vm_stat", 5*time.Second, 64<<10)
	if err != nil || !bytes.Contains(out, []byte("page size of")) {
		t.Fatalf("vm_stat: %v %q", err, out)
	}
	if _, err := RunTrustedHelper(context.Background(), "vm_stat", 5*time.Second, 16); err == nil ||
		!strings.Contains(err.Error(), "output too large") {
		t.Fatalf("output cap: err = %v", err)
	}
	start := time.Now()
	_, err = RunTrustedHelper(context.Background(), "iostat", 300*time.Millisecond, 64<<10, "-n", "0", "-c", "100", "-w", "1")
	if err == nil || !strings.Contains(err.Error(), "time limit") {
		t.Fatalf("timeout: err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("timed-out helper not stopped promptly: %s", time.Since(start))
	}
}

// Review pass 12: stderr is bounded too (a helper that floods stderr is
// stopped). vm_stat with an invalid option writes a short usage message; the
// cap is exercised with the writer directly.
func TestCapWriterBoundsStderr(t *testing.T) {
	stopped := false
	w := &capWriter{max: 8, stop: func() { stopped = true }}
	if _, err := w.Write([]byte("0123456789")); err == nil || !w.overflow || !stopped {
		t.Fatalf("cap writer: err=%v overflow=%v stopped=%v", err, w.overflow, stopped)
	}
}
