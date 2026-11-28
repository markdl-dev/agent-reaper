//go:build darwin

package state

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// FullSync forces a file's data to permanent storage. On macOS fsync does not
// guarantee that; F_FULLFSYNC does (fsync(2); research R5). Failure is an
// error: the caller must treat the data as not stored.
func FullSync(f *os.File) error {
	_, err := unix.FcntlInt(f.Fd(), unix.F_FULLFSYNC, 0)
	return err
}

// syncDir flushes a directory. F_FULLFSYNC on a directory descriptor is
// supported by APFS/HFS+; where a file system rejects it for directories the
// fsync fallback still orders the entry update.
func syncDir(d *os.File) error {
	if _, err := unix.FcntlInt(d.Fd(), unix.F_FULLFSYNC, 0); err != nil {
		if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOTTY) {
			return d.Sync()
		}
		return err
	}
	return nil
}

// DurableMethod names the flush mechanism for doctor.
func DurableMethod() string { return "F_FULLFSYNC" }
