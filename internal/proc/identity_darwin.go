//go:build darwin

package proc

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// ReadIdentity reads pid's current identity from kern.proc.pid and its
// executable from kern.procargs2. A process whose executable cannot be read
// returns an error, never a partial identity; a missing process returns
// ErrGone.
func ReadIdentity(pid int) (*LiveIdentity, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("invalid pid %d", pid)
	}
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		// An absent pid yields an empty result (EIO from x/sys); confirm the
		// absence against the full table before calling it gone.
		if t, terr := readTable(); terr == nil {
			if _, ok := t[pid]; !ok {
				return nil, ErrGone
			}
		}
		return nil, fmt.Errorf("sysctl kern.proc.pid.%d: %w", pid, err)
	}
	e := entryFromKinfo(kp)
	if e.pid != pid {
		return nil, ErrGone
	}
	id := &LiveIdentity{PID: pid, PPID: e.ppid, PGID: e.pgid, UID: e.uid, StartTime: e.start, Comm: e.comm, State: e.state}
	if e.state == StateZombie {
		return id, nil // exited; arguments are gone
	}
	buf, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, fmt.Errorf("process %d executable unreadable: %w", pid, err)
	}
	pa, err := ParseProcArgs2(buf)
	if err != nil {
		return nil, fmt.Errorf("process %d arguments malformed: %w", pid, err)
	}
	id.Exe = pa.Executable
	return id, nil
}

// ReadTableLite reads every process's table identity (no executable).
func ReadTableLite() (map[int]LiveIdentity, error) {
	t, err := readTable()
	if err != nil {
		return nil, err
	}
	out := make(map[int]LiveIdentity, len(t))
	for pid, e := range t {
		out[pid] = LiveIdentity{PID: pid, PPID: e.ppid, PGID: e.pgid, UID: e.uid, StartTime: e.start, Comm: e.comm, State: e.state}
	}
	return out, nil
}
