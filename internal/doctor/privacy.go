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
// macOS 26) is stopped at a time limit: the child is killed and reaped, and
// doctor reports the permission as unknown. The child only opens and closes
// the path named in probeEnv, then exits.
const (
	probeEnv            = "AGENT_REAPER_INTERNAL_OPEN_PROBE"
	privacyProbeTimeout = 5 * time.Second

	probeExitDenied  = 40
	probeExitMissing = 41
	probeExitOther   = 42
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
	f, err := os.Open(p)
	switch {
	case err == nil:
		_ = f.Close()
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

// openBounded opens and closes path in a probe child, waiting at most
// timeout. It returns the child's pid (0 when none started) and nil, an
// error wrapping fs.ErrPermission or fs.ErrNotExist, ErrProbeTimeout, or
// another error.
func openBounded(ctx context.Context, path string, timeout time.Duration) (int, error) {
	if _, nested := os.LookupEnv(probeEnv); nested {
		return 0, errors.New("privacy check refused inside a privacy check helper")
	}
	res, err := proc.RunSelf(ctx, timeout, []string{probeEnv + "=" + path})
	switch {
	case errors.Is(err, proc.ErrSelfNotReaped):
		return res.PID, fmt.Errorf("%w after %s; the helper was stopped but had not exited", ErrProbeTimeout, timeout)
	case err != nil:
		return res.PID, fmt.Errorf("privacy check helper: %w", err)
	case res.TimedOut:
		return res.PID, fmt.Errorf("%w after %s (helper stopped)", ErrProbeTimeout, timeout)
	}
	switch res.ExitCode {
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
