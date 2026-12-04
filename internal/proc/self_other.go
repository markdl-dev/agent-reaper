//go:build !unix

package proc

import (
	"context"
	"errors"
	"time"
)

// SelfResult is the outcome of one RunSelf call.
type SelfResult struct {
	PID      int
	ExitCode int
	Stderr   string
	TimedOut bool
}

// ErrSelfNotReaped is never returned on this platform.
var ErrSelfNotReaped = errors.New("helper did not exit after being killed")

// RunSelf is unavailable on this platform.
func RunSelf(context.Context, time.Duration, []string) (SelfResult, error) {
	return SelfResult{}, errors.New("not supported on this platform")
}
