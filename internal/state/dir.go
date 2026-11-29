// Package state owns agent-reaper's private state directory: validation,
// the exclusive state lock, and durable file writes (research R5, R7). It is
// the only package allowed to lock files.
package state

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Error is a state-directory problem that makes plan/apply refuse.
type Error struct{ Msg string }

func (e *Error) Error() string { return "state: " + e.Msg }

func errf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

// currentUID is replaceable in tests to simulate a foreign owner.
var currentUID = os.Getuid

// syncParent flushes a directory after an entry was created in it;
// replaceable in tests.
var syncParent = SyncDir

// Dir is a validated private state directory.
type Dir struct{ Path string }

// Open validates the state directory at path. When create is true (the
// default location) a missing directory is created with mode 0700; an
// explicit --state-dir is never created.
func Open(path string, create bool) (*Dir, error) {
	if !filepath.IsAbs(path) {
		return nil, errf("state directory %q must be an absolute path", path)
	}
	path = filepath.Clean(path)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, errf("cannot create parent of %s: %v", path, err)
		}
		if err := os.Mkdir(path, 0o700); err == nil {
			// Make the new directory entry itself durable.
			if err := syncParent(filepath.Dir(path)); err != nil {
				return nil, errf("cannot flush %s: %v", filepath.Dir(path), err)
			}
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, errf("cannot create %s: %v", path, err)
		}
		fi, err = os.Lstat(path)
	}
	if err != nil {
		return nil, errf("cannot use state directory %s: %v", path, err)
	}
	if err := checkPrivate(fi, path, true); err != nil {
		return nil, err
	}
	return &Dir{Path: path}, nil
}

// checkPrivate requires a directory (dir) or regular file owned by the
// invoking user, not a symlink, with no group/other permission bits.
func checkPrivate(fi fs.FileInfo, path string, dir bool) error {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		return errf("%s is a symbolic link", path)
	case dir && !fi.IsDir():
		return errf("%s is not a directory", path)
	case !dir && !fi.Mode().IsRegular():
		return errf("%s is not a regular file", path)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return errf("cannot read the owner of %s", path)
	}
	if int(st.Uid) != currentUID() {
		return errf("%s is owned by another user (uid %d)", path, st.Uid)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return errf("%s is accessible to other users (mode %v); expected private", path, fi.Mode().Perm())
	}
	want := fs.FileMode(0o600)
	if dir {
		want = 0o700
	}
	if fi.Mode().Perm() != want {
		return errf("%s has mode %v; expected %v", path, fi.Mode().Perm(), want)
	}
	return nil
}

// CheckPrivateFile validates an existing file inside the state directory.
func CheckPrivateFile(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkPrivate(fi, path, false)
}

// Subdir returns <state>/name, creating it with mode 0700 if missing, and
// validates it like the state directory itself.
func (d *Dir) Subdir(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errf("invalid subdirectory name %q", name)
	}
	p := filepath.Join(d.Path, name)
	if err := os.Mkdir(p, 0o700); err == nil {
		if err := syncParent(d.Path); err != nil {
			return "", errf("cannot flush %s: %v", d.Path, err)
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return "", errf("cannot create %s: %v", p, err)
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return "", errf("cannot use %s: %v", p, err)
	}
	if err := checkPrivate(fi, p, true); err != nil {
		return "", err
	}
	return p, nil
}

// Join returns a path inside the state directory for a validated plain name.
func (d *Dir) Join(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return "", errf("invalid state file name %q", name)
	}
	return filepath.Join(d.Path, name), nil
}

// CheckPrivateDirPath validates an existing directory path (Lstat: a symlink
// is refused). A missing path returns an error wrapping fs.ErrNotExist.
func CheckPrivateDirPath(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	return checkPrivate(fi, path, true)
}

// CheckPrivateOpen validates an already opened regular file through its
// descriptor (no path re-resolution between open and check).
func CheckPrivateOpen(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return checkPrivate(fi, f.Name(), false)
}
