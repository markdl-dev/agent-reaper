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
}

// ErrSelfNotReaped is never returned on this platform.
var ErrSelfNotReaped = errors.New("helper had not exited")

// RunSelf is unavailable on this platform.
func RunSelf(context.Context, time.Duration, []string) (SelfResult, error) {
	return SelfResult{}, errors.New("not supported on this platform")
}
