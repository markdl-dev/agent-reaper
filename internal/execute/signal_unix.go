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
// test/lint). It refuses pids <= 1 (no group or broadcast signals, spec
// FR-029) and any signal other than SIGTERM (cleanup plans) or SIGKILL (which
// the engine sends only for an authorized escalation plan, FR-034).
type UnixSignaller struct{}

// Signal implements Signaller.
func (UnixSignaller) Signal(pid int, sig syscall.Signal) error {
	if pid <= 1 {
		return fmt.Errorf("refusing to signal pid %d", pid)
	}
	if sig != syscall.SIGTERM && sig != syscall.SIGKILL {
		return fmt.Errorf("refusing signal %v: only SIGTERM (graceful stop) or SIGKILL (authorized escalation)", sig)
	}
	return unix.Kill(pid, sig)
}
