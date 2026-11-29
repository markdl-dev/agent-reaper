package execute

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/unix"
)

// Signaller sends one signal to one process.
type Signaller interface {
	Signal(pid int, sig syscall.Signal) error
}

// UnixSignaller is the only place the product sends signals (enforced by
// test/lint). It refuses non-positive pids (no group or broadcast signals,
// spec FR-029) and, in this build, any signal other than SIGTERM (no forced
// termination; FR-030).
type UnixSignaller struct{}

// Signal implements Signaller.
func (UnixSignaller) Signal(pid int, sig syscall.Signal) error {
	if pid <= 1 {
		return fmt.Errorf("refusing to signal pid %d", pid)
	}
	if sig != syscall.SIGTERM {
		return fmt.Errorf("refusing signal %v: only graceful stop requests are supported", sig)
	}
	return unix.Kill(pid, sig)
}
