package hygiene

import (
	"context"

	"golang.org/x/sys/unix"
)

// Darwin identifies mounted filesystems by device. The walker checks the
// device before accounting and rechecks identity on opened directories.
func mountID(_ int, st unix.Stat_t) (uint64, error) {
	return uint64(st.Dev), nil
}

func openChild(fd int, name string, flags int) (int, error) {
	return unix.Openat(fd, name, flags, 0)
}

func statChild(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return unix.Fstatat(fd, name, st, unix.AT_SYMLINK_NOFOLLOW)
}
