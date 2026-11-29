//go:build darwin

package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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

// runHelperAllowStatus is runHelper that also accepts the given non-zero exit
// status (for helpers that report partial results with it).
func runHelperAllowStatus(ctx context.Context, name string, okStatus int, args ...string) ([]byte, error) {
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
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == okStatus && ctx.Err() == nil {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w (%s)", name, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// TrustedHelper returns the fixed path the collector executes for a helper.
func TrustedHelper(name string) (string, bool) {
	p, ok := trustedHelpers[name]
	return p, ok
}
