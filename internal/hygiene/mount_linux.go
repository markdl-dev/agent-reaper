package hygiene

import (
	"context"

	"golang.org/x/sys/unix"
)

// Device and inode alone cannot distinguish a bind mount of the same root.
func mountID(fd int, _ unix.Stat_t) (uint64, error) {
	var st unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID, &st); err != nil {
		return 0, err
	}
	if st.Mask&unix.STATX_MNT_ID == 0 {
		return 0, unix.ENOTSUP
	}
	return st.Mnt_id, nil
}

func openChild(fd int, name string, flags int) (int, error) {
	return unix.Openat2(fd, name, &unix.OpenHow{
		Flags: uint64(flags), Resolve: unix.RESOLVE_NO_XDEV,
	})
}

// O_PATH obtains metadata without opening devices for I/O. Never fall back
// to a path lookup if the kernel cannot enforce the mount boundary.
func statChild(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	child, err := openChild(fd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC)
	if err != nil {
		return err
	}
	defer unix.Close(child)
	if err := ctx.Err(); err != nil {
		return err
	}
	return unix.Fstat(child, st)
}
