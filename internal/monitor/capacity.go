package monitor

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func statfs(path string) (FSInfo, error) {
	return readVolume(path, descriptorCapacity, unix.Fstat)
}

// Pin the filesystem across both reads even if the path changes mounts.
func readVolume(path string, capacity func(int) (FSInfo, error), stat func(int, *unix.Stat_t) error) (FSInfo, error) {
	var target unix.Stat_t
	if err := unix.Stat(path, &target); err != nil {
		return FSInfo{}, err
	}
	switch target.Mode & unix.S_IFMT {
	case unix.S_IFDIR, unix.S_IFREG:
	default:
		return FSInfo{}, errors.New("unsupported filesystem target")
	}
	fd, err := openVolume(path, target)
	if err != nil {
		return FSInfo{}, err
	}
	defer unix.Close(fd)
	info, err := capacity(fd)
	if err != nil {
		return FSInfo{}, err
	}
	var st unix.Stat_t
	if err := stat(fd, &st); err != nil {
		return FSInfo{}, err
	}
	// Linux O_PATH can also pin a special file swapped in after Stat.
	if st.Mode&unix.S_IFMT != unix.S_IFDIR && st.Mode&unix.S_IFMT != unix.S_IFREG {
		return FSInfo{}, errors.New("filesystem target changed")
	}
	info.Dev = uint64(st.Dev)
	return info, nil
}

func descriptorCapacity(fd int) (FSInfo, error) {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return FSInfo{}, err
	}
	return StatfsCapacity(fs)
}

// StatfsCapacity converts block counts to bytes without looking up a path.
// The caller supplies device identity separately.
func StatfsCapacity(fs unix.Statfs_t) (FSInfo, error) {
	return capacityBytes(fs.Blocks, fs.Bfree, fs.Bavail, accountingUnit(fs))
}

func capacityBytes(blocks, free, avail, unit uint64) (FSInfo, error) {
	if unit == 0 || blocks == 0 || free > blocks || avail > free || blocks > math.MaxUint64/unit {
		return FSInfo{}, errors.New("invalid filesystem capacity")
	}
	return FSInfo{Total: blocks * unit, Free: free * unit, Avail: avail * unit}, nil
}
