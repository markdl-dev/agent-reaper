//go:build darwin

package execute

import (
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// kqueueWatcher uses EVFILT_PROC with NOTE_EXIT|NOTE_EXEC|NOTE_FORK. The
// knote binds to the process object at registration, so registering before
// the final identity check closes the gap to exits and execs (research R8).
type kqueueWatcher struct{ kq int }

// NewWatcher returns the darwin kqueue watcher.
func NewWatcher() (Watcher, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return nil, fmt.Errorf("kqueue: %w", err)
	}
	unix.CloseOnExec(kq)
	return &kqueueWatcher{kq: kq}, nil
}

func (w *kqueueWatcher) Add(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("invalid pid %d", pid)
	}
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ENABLE|unix.EV_CLEAR)
	ev.Fflags = unix.NOTE_EXIT | unix.NOTE_EXEC | unix.NOTE_FORK
	if _, err := unix.Kevent(w.kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		if errors.Is(err, unix.ESRCH) {
			return ErrGone
		}
		return fmt.Errorf("kevent add %d: %w", pid, err)
	}
	return nil
}

// keventBatch is the per-call buffer; collect keeps reading (without
// blocking) until a short batch shows the queue is empty.
var keventBatch = 64

func (w *kqueueWatcher) collect(ts *unix.Timespec) ([]Event, error) {
	var out []Event
	buf := make([]unix.Kevent_t, keventBatch)
	for {
		n, err := unix.Kevent(w.kq, nil, buf, ts)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("kevent: %w", err)
		}
		for _, e := range buf[:n] {
			pid := int(e.Ident)
			if e.Fflags&unix.NOTE_FORK != 0 {
				out = append(out, Event{PID: pid, Kind: EventFork})
			}
			if e.Fflags&unix.NOTE_EXEC != 0 {
				out = append(out, Event{PID: pid, Kind: EventExec})
			}
			if e.Fflags&unix.NOTE_EXIT != 0 {
				out = append(out, Event{PID: pid, Kind: EventExit})
			}
		}
		if n < len(buf) {
			return out, nil
		}
		ts = &unix.Timespec{} // more may be queued: drain without blocking
	}
}

func (w *kqueueWatcher) Pending() ([]Event, error) {
	return w.collect(&unix.Timespec{})
}

func (w *kqueueWatcher) Wait(timeout time.Duration) ([]Event, error) {
	if timeout < 0 {
		timeout = 0
	}
	ts := unix.NsecToTimespec(int64(timeout))
	return w.collect(&ts)
}

func (w *kqueueWatcher) Close() error { return unix.Close(w.kq) }
