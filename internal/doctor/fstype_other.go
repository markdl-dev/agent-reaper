//go:build !darwin

package doctor

import (
	"fmt"

	"golang.org/x/sys/unix"
)

var networkMagic = map[int64]string{0x6969: "nfs", 0x517B: "smb", 0xFF534D42: "cifs", 0xFE534D42: "smb2", 0x65735546: "fuse"}

// fileSystemType names the file system holding dir and whether it is a
// network or user-space file system.
func fileSystemType(dir string) (string, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", false
	}
	if n, ok := networkMagic[int64(st.Type)]; ok {
		return n, true
	}
	return fmt.Sprintf("local (type %#x)", st.Type), false
}
