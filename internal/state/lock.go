package state

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrBusy means another agent-reaper command holds the state lock.
var ErrBusy = errors.New("another agent-reaper command (plan, apply or watch) holds the state lock")

// Lock is a held exclusive state lock. The kernel releases it when the
// descriptor closes, including when the process dies; it is never broken by
// inference from process ids or file age (spec FR-022).
type Lock struct{ f *os.File }

const lockName = "lock"

func (d *Dir) openLockDir() (*os.File, error) {
	dir, err := os.OpenFile(d.Path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, errf("cannot open state directory %s: %v", d.Path, err)
	}
	return dir, nil
}

func openLock(ctx context.Context, dir *os.File, flags int) (*os.File, error) {
	if err := CheckPrivateOpenDir(dir); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, err := unix.Openat(int(dir.Fd()), lockName, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), filepath.Join(dir.Name(), lockName))
	if !PrivateFileAttached(dir, f) {
		_ = f.Close()
		return nil, errf("unsafe state lock %s", f.Name())
	}
	return f, nil
}

// Lock acquires the exclusive, non-blocking state lock on <state>/lock.
func (d *Dir) Lock() (*Lock, error) {
	dir, err := d.openLockDir()
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return LockAt(context.Background(), dir)
}

// LockAt takes the same lock using the caller's pinned private directory.
func LockAt(ctx context.Context, dir *os.File) (*Lock, error) {
	f, err := openLock(ctx, dir, unix.O_RDWR|unix.O_CREAT)
	if err != nil {
		return nil, errf("cannot open state lock in %s: %v", dir.Name(), err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, errf("cannot lock %s: %v", f.Name(), err)
	}
	return &Lock{f: f}, nil
}

// AttachedTo checks that the directory still names the held lock.
func (l *Lock) AttachedTo(dir *os.File) bool {
	return l.f != nil && PrivateFileAttached(dir, l.f)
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
// The read-only probe never creates the lock or follows a symlink at
// the state directory or lock name.
func (d *Dir) LockHeld() (bool, error) {
	dir, err := d.openLockDir()
	if err != nil {
		return false, err
	}
	defer dir.Close()
	f, err := openLock(context.Background(), dir, unix.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, errf("cannot open state lock in %s: %v", dir.Name(), err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			return true, nil
		}
		return false, errf("cannot probe %s: %v", f.Name(), err)
	}
	return false, nil // closing f releases the probe
}
