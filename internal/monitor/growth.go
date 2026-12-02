package monitor

import (
	"context"
	"errors"
	"io"
	"os"
	"path"

	"golang.org/x/sys/unix"
)

// Growth measurement statuses (data-model.md Growth record.status). A
// successful measurement has an empty status and a size.
const (
	GrowthAbsent  = "absent"
	GrowthDenied  = "denied"
	GrowthTimeout = "timeout"
	GrowthError   = "error"
)

// GrowthResult is one measurement of a target: its allocated size and, with
// a pattern, the size of each matching immediate subdirectory. Status is
// empty on success; otherwise Size is 0 and Subdirs is empty (a partial count
// is never reported as a size).
type GrowthResult struct {
	Size    int64
	Status  string
	Subdirs []SubdirSize
}

// SubdirSize is the allocated size of one subdirectory matched by the
// target's pattern. Name is the raw directory entry name; callers sanitize
// and redact it before display or recording.
type SubdirSize struct {
	Name string
	Size int64
}

// Seams for tests: entry status without following links, and opening a
// directory without following links. Nothing else is ever opened.
var (
	growthFstatat = func(dirfd int, name string, st *unix.Stat_t) error {
		return unix.Fstatat(dirfd, name, st, unix.AT_SYMLINK_NOFOLLOW)
	}
	growthOpenDir = func(dirfd int, name string) (int, error) {
		return unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	}
)

// errDenied and errTimeout end a walk; their status replaces any size.
var (
	errDenied  = errors.New(GrowthDenied)
	errTimeout = errors.New(GrowthTimeout)
)

type fileID struct{ dev, ino uint64 }

// walker sums allocated blocks (st_blocks × 512) of one tree, like
// `du -skx`: it never follows a symbolic link, never leaves the root's
// filesystem, counts each hard-linked file once, and never opens anything
// but directories (research R10).
type walker struct {
	ctx  context.Context
	dev  uint64
	seen map[fileID]bool
}

// MeasureGrowth measures the target root and, when pattern is set, each
// immediate subdirectory whose name matches it (FR-031, FR-032). The context
// deadline is the target's time limit.
func MeasureGrowth(ctx context.Context, root, pattern string) GrowthResult {
	var st unix.Stat_t
	if err := unix.Lstat(root, &st); err != nil {
		switch {
		case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
			return GrowthResult{Status: GrowthAbsent}
		case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
			return GrowthResult{Status: GrowthDenied}
		}
		return GrowthResult{Status: GrowthError}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		// A symbolic link (never followed) or another kind of file.
		return GrowthResult{Status: GrowthError}
	}
	fd, err := growthOpenDir(unix.AT_FDCWD, root)
	if err != nil {
		return GrowthResult{Status: statusOf(err)}
	}
	var fst unix.Stat_t
	if err := unix.Fstat(fd, &fst); err != nil || fst.Dev != st.Dev || fst.Ino != st.Ino {
		unix.Close(fd) // the root changed between check and open
		return GrowthResult{Status: GrowthError}
	}
	w := &walker{ctx: ctx, dev: uint64(fst.Dev), seen: map[fileID]bool{}}
	res := GrowthResult{}
	size, err := w.dir(fd, int64(fst.Blocks)*512, func(name string, isDir bool, sub int64) {
		if pattern == "" || !isDir {
			return
		}
		if ok, _ := path.Match(pattern, name); ok {
			res.Subdirs = append(res.Subdirs, SubdirSize{Name: name, Size: sub})
		}
	})
	if err != nil {
		return GrowthResult{Status: statusOf(err)}
	}
	res.Size = size
	return res
}

func statusOf(err error) string {
	switch {
	case errors.Is(err, errTimeout), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return GrowthTimeout
	case errors.Is(err, errDenied), errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
		return GrowthDenied
	case errors.Is(err, unix.ENOENT):
		return GrowthAbsent
	}
	return GrowthError
}

// dir sums the open directory fd (which it closes) and everything below it
// on the same filesystem. own is the directory's own allocated size. child,
// when set, is told each counted entry's size (top level only).
func (w *walker) dir(fd int, own int64, child func(name string, isDir bool, size int64)) (int64, error) {
	if err := w.ctx.Err(); err != nil {
		unix.Close(fd)
		return 0, errTimeout
	}
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	total := own
	for {
		if err := w.ctx.Err(); err != nil {
			return 0, errTimeout
		}
		names, err := f.Readdirnames(1024)
		for _, name := range names {
			n, isDir, err := w.entry(fd, name)
			if err != nil {
				return 0, err
			}
			total += n
			if child != nil {
				child(name, isDir, n)
			}
		}
		if errors.Is(err, io.EOF) || (err == nil && len(names) == 0) {
			return total, nil
		}
		if err != nil {
			if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
				return 0, errDenied
			}
			return 0, err
		}
	}
}

// entry returns the allocated size of one directory entry and whether it
// was a directory that was descended into. Vanished entries count 0.
func (w *walker) entry(dirfd int, name string) (int64, bool, error) {
	var st unix.Stat_t
	if err := growthFstatat(dirfd, name, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return 0, false, nil // vanished mid-walk
		}
		if errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM) {
			return 0, false, errDenied
		}
		return 0, false, err
	}
	if uint64(st.Dev) != w.dev {
		return 0, false, nil // another filesystem (a mount point)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		// Regular files, symbolic links (not followed), FIFOs, sockets and
		// devices: their own allocation only; nothing is opened.
		if st.Nlink > 1 {
			id := fileID{uint64(st.Dev), uint64(st.Ino)}
			if w.seen[id] {
				return 0, false, nil
			}
			w.seen[id] = true
		}
		return int64(st.Blocks) * 512, false, nil
	}
	fd, err := growthOpenDir(dirfd, name)
	if err != nil {
		switch {
		case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
			return 0, false, nil // vanished, or replaced by a link or file mid-walk
		case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM):
			return 0, false, errDenied
		}
		return 0, false, err
	}
	var fst unix.Stat_t
	if err := unix.Fstat(fd, &fst); err != nil || fst.Dev != st.Dev || fst.Ino != st.Ino {
		unix.Close(fd)
		return 0, false, nil // replaced between stat and open
	}
	n, err := w.dir(fd, int64(fst.Blocks)*512, nil)
	return n, true, err
}
