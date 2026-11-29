// Package execute applies authorized cleanup plans (F02 increment B): it
// re-qualifies whole trees, watches each member for exit, program
// replacement and fork before its final identity check, sends individual
// graceful stop requests, and records every outcome durably.
package execute

import (
	"errors"
	"time"
)

// EventKind is what happened to a watched process.
type EventKind int

// Event kinds.
const (
	EventExit EventKind = iota + 1
	EventExec
	EventFork
)

func (k EventKind) String() string {
	switch k {
	case EventExit:
		return "exit"
	case EventExec:
		return "exec"
	case EventFork:
		return "fork"
	}
	return "unknown"
}

// Event is one observation for a watched pid.
type Event struct {
	PID  int
	Kind EventKind
}

// ErrUnsupported means this platform cannot watch for program replacement;
// apply refuses (research R9).
var ErrUnsupported = errors.New("program-replacement watching is unavailable on this platform")

// ErrGone means the process exited before it could be watched.
var ErrGone = errors.New("process exited before it could be watched")

// Watcher reports exit, exec and fork of registered processes. It can watch
// but never signal.
type Watcher interface {
	// Add starts watching pid; ErrGone when it no longer exists.
	Add(pid int) error
	// Pending returns events already delivered, without blocking.
	Pending() ([]Event, error)
	// Wait blocks up to timeout for at least one event.
	Wait(timeout time.Duration) ([]Event, error)
	Close() error
}
