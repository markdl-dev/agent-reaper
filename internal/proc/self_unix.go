//go:build unix

package proc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// SelfResult is the outcome of one RunSelf call.
type SelfResult struct {
	PID      int    // the child's pid (0 when it did not start)
	ExitCode int    // its exit status; -1 when it was killed
	Stderr   string // at most selfStderrMax bytes of its error output
	TimedOut bool   // the time limit passed and the child was killed
}

// ErrSelfNotReaped means the child was killed at its time limit but had not
// exited selfReapGrace later. RunSelf then returns instead of waiting; the
// wait for that one child continues until it exits.
var ErrSelfNotReaped = errors.New("helper did not exit after being killed")

const (
	selfStderrMax = 4 << 10
	selfReapGrace = time.Second
)

// RunSelf re-executes this program, with no arguments, only env as its
// environment, no standard input or output and "/" as its directory, for one
// bounded read-only check (doctor's privacy probe). When timeout passes, the
// child alone is killed (SIGKILL, by exec.CommandContext) and reaped before
// RunSelf returns. A non-zero exit is reported in ExitCode, not as an error.
func RunSelf(ctx context.Context, timeout time.Duration, env []string) (SelfResult, error) {
	var res SelfResult
	exe, err := os.Executable()
	if err != nil {
		return res, fmt.Errorf("own executable: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = env
	cmd.Dir = "/"
	stderr := &headBuffer{max: selfStderrMax}
	cmd.Stderr = stderr
	// Bounds the stderr copy after the child is gone or killed.
	cmd.WaitDelay = selfReapGrace
	if err := cmd.Start(); err != nil {
		return res, err
	}
	res.PID = cmd.Process.Pid
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	hard := time.NewTimer(timeout + 2*selfReapGrace)
	defer hard.Stop()
	select {
	case <-done:
	case <-hard.C:
		res.TimedOut = true
		return res, ErrSelfNotReaped
	}
	res.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
	res.ExitCode = cmd.ProcessState.ExitCode()
	res.Stderr = string(stderr.buf)
	return res, nil
}

// headBuffer keeps the first max bytes written and discards the rest.
type headBuffer struct {
	buf []byte
	max int
}

func (b *headBuffer) Write(p []byte) (int, error) {
	if room := b.max - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}
