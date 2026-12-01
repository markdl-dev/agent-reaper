//go:build darwin

package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// helperTimeout bounds every external read-only helper invocation.
const helperTimeout = 5 * time.Second

// runHelper runs a read-only helper with fixed argv, C locale and a timeout.
// trustedHelpers maps helper names to fixed system paths; PATH is never used,
// so a user-controlled binary cannot run under the read-only guarantee.
var trustedHelpers = map[string]string{
	"ps":        "/bin/ps",
	"launchctl": "/bin/launchctl",
	"lsof":      "/usr/sbin/lsof",
	// Monitoring (spec 003 research R1, R2): read-only host statistics.
	"vm_stat": "/usr/bin/vm_stat",
	"iostat":  "/usr/sbin/iostat",
	// Kernel-zone counter (spec 003 FR-009, research R3); read-only.
	"zprint": "/usr/bin/zprint",
}

func runHelper(ctx context.Context, name string, args ...string) ([]byte, error) {
	bin, ok := trustedHelpers[name]
	if !ok {
		return nil, fmt.Errorf("helper %q is not allowlisted", name)
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w (%s)", name, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// runHelperStream runs an allowlisted helper with its standard output
// written to w as it arrives (never buffered whole) and stderr capped. It
// accepts okStatus as a successful exit (lsof exits 1 when some pids have
// no files it can list; its output for the others is still valid).
func runHelperStream(ctx context.Context, name string, okStatus int, w io.Writer, args ...string) error {
	bin, ok := trustedHelpers[name]
	if !ok {
		return fmt.Errorf("helper %q is not allowlisted", name)
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	stderr := &capWriter{max: 64 << 10, stop: cancel}
	cmd.Stdout = w
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case stderr.overflow:
		return fmt.Errorf("%s: error output too large", name)
	case ctx.Err() != nil:
		return fmt.Errorf("%s: %w", name, ctx.Err())
	case errors.As(err, &ee) && ee.ExitCode() == okStatus:
		return nil
	case err != nil:
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// TrustedHelper returns the fixed path the collector executes for a helper.
func TrustedHelper(name string) (string, bool) {
	p, ok := trustedHelpers[name]
	return p, ok
}

// capWriter collects output up to max bytes; beyond that it records the
// overflow and stops the helper.
type capWriter struct {
	buf      bytes.Buffer
	max      int
	overflow bool
	stop     context.CancelFunc
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		w.overflow = true
		w.stop()
		return 0, errors.New("output too large")
	}
	return w.buf.Write(p)
}

// RunTrustedHelper runs an allowlisted read-only helper from its fixed path
// with the C locale, a per-call time limit and an output cap (spec 003
// FR-011). On timeout or overflow only this helper child is stopped.
func RunTrustedHelper(ctx context.Context, name string, timeout time.Duration, maxOutput int, args ...string) ([]byte, error) {
	bin, ok := trustedHelpers[name]
	if !ok {
		return nil, fmt.Errorf("helper %q is not allowlisted", name)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out := &capWriter{max: maxOutput, stop: cancel}
	stderr := &capWriter{max: 64 << 10, stop: cancel}
	cmd.Stdout = out
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	switch {
	case out.overflow:
		return nil, fmt.Errorf("%s: output too large (over %d bytes)", name, maxOutput)
	case stderr.overflow:
		return nil, fmt.Errorf("%s: error output too large", name)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("%s: time limit %s exceeded", name, timeout)
	case err != nil:
		msg := strings.TrimSpace(stderr.buf.String())
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("%s: %w (%s)", name, err, msg)
	}
	return out.buf.Bytes(), nil
}
