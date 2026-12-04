//go:build unix

package proc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"time"
)

// SelfResult is the outcome of one RunSelf call.
type SelfResult struct {
	PID      int    // the child's pid (0 when it did not start)
	ExitCode int    // its exit status; -1 when a signal ended it
	Stderr   string // at most selfStderrMax bytes of its error output
}

// ErrSelfNotReaped means the child had not exited by the bound. RunSelf has
// then released everything it held for the child and stopped waiting.
var ErrSelfNotReaped = errors.New("helper had not exited")

const (
	selfStderrMax = 4 << 10
	selfPoll      = 5 * time.Millisecond
)

// RunSelf re-executes this program, with no arguments, only env as its
// environment, /dev/null as standard input and output, and "/" as its
// directory, for one bounded read-only check (doctor's privacy probe). The
// child is expected to end itself before bound; RunSelf never signals it.
//
// RunSelf starts no goroutine and blocks no thread: it polls wait4 with
// WNOHANG, and reads the child's error output from a pipe only after the
// child has been reaped. It returns by bound (or when ctx ends) in every
// case. When the child has not exited by then, RunSelf closes its end of the
// pipe and returns ErrSelfNotReaped: nothing of the child is left in this
// process except its process-table entry. The child is collected by a later
// wait, or by the system once this process exits and the child is
// re-parented to init.
func RunSelf(ctx context.Context, bound time.Duration, env []string) (SelfResult, error) {
	var res SelfResult
	exe, err := os.Executable()
	if err != nil {
		return res, fmt.Errorf("own executable: %w", err)
	}
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		return res, err
	}
	defer stdin.Close()
	stdout, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return res, err
	}
	defer stdout.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return res, err
	}
	defer r.Close()
	deadline := time.Now().Add(bound)
	p, err := os.StartProcess(exe, []string{exe}, &os.ProcAttr{Dir: "/", Env: env, Files: []*os.File{stdin, stdout, w}})
	_ = w.Close() // only the child holds the write end now
	if err != nil {
		return res, err
	}
	res.PID = p.Pid
	// The child is waited for by pid below; the handle is not used again.
	_ = p.Release()
	for {
		var ws syscall.WaitStatus
		got, err := syscall.Wait4(res.PID, &ws, syscall.WNOHANG, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case err != nil:
			return res, fmt.Errorf("wait for helper %d: %w", res.PID, err)
		case got == res.PID:
			res.ExitCode = -1
			if ws.Exited() {
				res.ExitCode = ws.ExitStatus()
			}
			// The child is gone, so the read ends at EOF; the deadline only
			// guards against an inherited write end.
			_ = r.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			b, _ := io.ReadAll(io.LimitReader(r, selfStderrMax))
			res.Stderr = string(b)
			return res, nil
		}
		if !time.Now().Before(deadline) {
			return res, ErrSelfNotReaped
		}
		if ctx.Err() != nil {
			// Not a timeout of the check: the caller gave up. The child is
			// left exactly as on ErrSelfNotReaped.
			return res, fmt.Errorf("helper %d still running: %w", res.PID, ctx.Err())
		}
		time.Sleep(selfPoll)
	}
}
