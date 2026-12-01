package state

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// ErrBusy means another agent-reaper command holds the state lock.
var ErrBusy = errors.New("another agent-reaper command (plan, apply or watch) holds the state lock")

// Lock is a held exclusive state lock. The kernel releases it when the
// descriptor closes, including when the process dies; it is never broken by
// inference from process ids or file age (spec FR-022).
type Lock struct{ f *os.File }

const lockName = "lock"

// Lock acquires the exclusive, non-blocking state lock on <state>/lock.
func (d *Dir) Lock() (*Lock, error) {
	p := filepath.Join(d.Path, lockName)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errf("cannot open state lock %s: %v", p, err)
	}
	fi, err := f.Stat()
	if err == nil {
		err = checkPrivate(fi, p, false)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, errf("cannot lock %s: %v", p, err)
	}
	return &Lock{f: f}, nil
}

// Release drops the lock.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

// LockHeld reports whether another descriptor currently holds the state lock.
// It never creates the lock file and never follows a symlink; used only by the
// read-only audit command to tell an in-progress record from damage.
func (d *Dir) LockHeld() (bool, error) {
	p := filepath.Join(d.Path, lockName)
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errf("cannot open state lock %s: %v", p, err)
	}
	defer f.Close()
	if err := CheckPrivateOpen(f); err != nil {
		return false, err // same rule as Lock: a non-private lock file is unusable
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return true, nil
		}
		return false, errf("cannot probe %s: %v", p, err)
	}
	return false, nil // closing f releases the probe
}
