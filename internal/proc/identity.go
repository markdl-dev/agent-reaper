package proc

import (
	"errors"
	"time"
)

// ErrGone means the process no longer exists.
var ErrGone = errors.New("process not found")

// LiveIdentity is a single-process identity read taken immediately before an
// action (F02 research R11). Exe is the raw executable path; it is empty in
// table reads, which do not read process arguments.
type LiveIdentity struct {
	PID       int
	PPID      int
	PGID      int
	UID       int
	StartTime time.Time
	Exe       string
	Comm      string
	State     State
}
