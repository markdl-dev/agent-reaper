package monitor

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func statfs(path string) (FSInfo, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return FSInfo{}, err
	}
	info, err := StatfsCapacity(fs)
	if err != nil {
		return FSInfo{}, err
	}
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return FSInfo{}, err
	}
	info.Dev = uint64(st.Dev)
	return info, nil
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
