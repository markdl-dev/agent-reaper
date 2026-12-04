package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// The macOS privacy check opens one directory in a child process of this
// same program, so an open that blocks (observed for over nine minutes on
// macOS 26) cannot hold doctor. The child opens and closes the path named in
// probeEnv and exits; if the open has not returned by the limit in
// probeLimitEnv, the child exits by itself (nothing signals it). doctor waits
// at most the limit plus probeGrace, with no goroutine or blocked thread of
// its own (proc.RunSelf), and reports the permission as unknown on timeout.
const (
	probeEnv            = "AGENT_REAPER_INTERNAL_OPEN_PROBE"
	probeLimitEnv       = "AGENT_REAPER_INTERNAL_OPEN_PROBE_LIMIT"
	privacyProbeTimeout = 5 * time.Second

	probeExitDenied  = 40
	probeExitMissing = 41
	probeExitOther   = 42
	probeExitTimeout = 43
)

// probeGrace is how long doctor waits past the limit for the child to exit
// and be reaped; probeExtraEnv is added to the child's environment. Both are
// variables for tests only.
var (
	probeGrace    = time.Second
	probeExtraEnv []string
)

// ErrProbeTimeout means the privacy check did not finish within its time
// limit; whether access is granted is unknown.
var ErrProbeTimeout = errors.New("timed out")

// ChildMain runs the probe child when this process was started as one. It
// returns ok=false otherwise; callers then continue normally.
func ChildMain() (code int, ok bool) {
	p, ok := os.LookupEnv(probeEnv)
	if !ok {
		return 0, false
	}
	limit, err := time.ParseDuration(os.Getenv(probeLimitEnv))
	if err != nil || limit <= 0 {
		limit = privacyProbeTimeout
	}
	done := make(chan error, 1)
	go func() {
		f, err := os.Open(p)
		if err == nil {
			err = f.Close()
		}
		done <- err
	}()
	select {
	case err = <-done:
	case <-time.After(limit):
		// The caller exits now; process exit ends the blocked open too.
		return probeExitTimeout, true
	}
	switch {
	case err == nil:
		return 0, true
	case errors.Is(err, fs.ErrPermission):
		return probeExitDenied, true
	case errors.Is(err, fs.ErrNotExist):
		return probeExitMissing, true
	default:
		fmt.Fprintln(os.Stderr, err)
		return probeExitOther, true
	}
}

// openBounded opens and closes path in a probe child limited to timeout,
// waiting at most timeout plus probeGrace. It returns the child's pid (0 when none started) and nil, an
// error wrapping fs.ErrPermission or fs.ErrNotExist, ErrProbeTimeout, or
// another error.
func openBounded(ctx context.Context, path string, timeout time.Duration) (int, error) {
	if _, nested := os.LookupEnv(probeEnv); nested {
		return 0, errors.New("privacy check refused inside a privacy check helper")
	}
	env := append([]string{probeEnv + "=" + path, probeLimitEnv + "=" + timeout.String()}, probeExtraEnv...)
	res, err := proc.RunSelf(ctx, timeout+probeGrace, env)
	switch {
	case errors.Is(err, proc.ErrSelfNotReaped):
		return res.PID, fmt.Errorf("%w after %s; the helper had not exited %s later and was left to end by itself", ErrProbeTimeout, timeout, probeGrace)
	case err != nil:
		return res.PID, fmt.Errorf("privacy check helper: %w", err)
	}
	switch res.ExitCode {
	case probeExitTimeout:
		return res.PID, fmt.Errorf("%w after %s (helper ended itself)", ErrProbeTimeout, timeout)
	case 0:
		return res.PID, nil
	case probeExitDenied:
		return res.PID, &fs.PathError{Op: "open", Path: path, Err: fs.ErrPermission}
	case probeExitMissing:
		return res.PID, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	default:
		msg := strings.TrimSpace(res.Stderr)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return res.PID, fmt.Errorf("privacy check helper exited %d: %s", res.ExitCode, msg)
	}
}
