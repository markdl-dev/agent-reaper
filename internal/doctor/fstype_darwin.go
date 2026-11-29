//go:build darwin

package doctor

import (
	"bytes"

	"golang.org/x/sys/unix"
)

var networkFS = map[string]bool{"nfs": true, "smbfs": true, "afpfs": true, "webdav": true, "ftp": true, "macfuse": true, "osxfuse": true}

// fileSystemType names the file system holding dir and whether it is a
// network or user-space file system.
func fileSystemType(dir string) (string, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", false
	}
	b := make([]byte, len(st.Fstypename))
	for i, c := range st.Fstypename {
		b[i] = byte(c)
	}
	name := string(bytes.TrimRight(b, "\x00"))
	return name, networkFS[name]
}
