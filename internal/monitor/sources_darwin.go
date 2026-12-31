//go:build darwin

package monitor

import (
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// DefaultSources returns the read-only darwin sources (research R1, R2, R4).
func DefaultSources() Sources {
	return Sources{
		GOOS:         "darwin",
		GOARCH:       runtime.GOARCH,
		SysctlRaw:    func(n string) ([]byte, error) { return unix.SysctlRaw(n) },
		SysctlUint64: func(n string) (uint64, error) { return unix.SysctlUint64(n) },
		SysctlUint32: unix.SysctlUint32,
		Helper:       proc.RunTrustedHelper,
		Statfs:       statfs,
		ReadFile:     os.ReadFile,
		Sleep:        sleepCtx,
		Now:          time.Now,
		CPUs:         runtime.NumCPU,
	}
}

func openVolume(path string, target unix.Stat_t) (int, error) {
	// Darwin sys/fcntl.h defines O_SEARCH as O_EXEC | O_DIRECTORY.
	const search = 0x40000000 | unix.O_DIRECTORY | unix.O_CLOEXEC
	if target.Mode&unix.S_IFMT == unix.S_IFDIR {
		return unix.Open(path, search, 0)
	}

	// Darwin has no O_PATH. Pin the parent and verify the file relative
	// to it. Opening the file itself could race replacement by a device.
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		// The resolution error may contain the private target path.
		return -1, unix.ESTALE
	}
	fd, err := unix.Open(filepath.Dir(resolved), search, 0)
	if err != nil {
		return -1, err
	}
	var parent, file unix.Stat_t
	if err = unix.Fstat(fd, &parent); err == nil {
		err = unix.Fstatat(fd, filepath.Base(resolved), &file, unix.AT_SYMLINK_NOFOLLOW)
	}
	if err == nil && (file.Mode&unix.S_IFMT != unix.S_IFREG || file.Dev != parent.Dev ||
		file.Dev != target.Dev || file.Ino != target.Ino) {
		err = unix.ESTALE
	}
	if err != nil {
		unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func accountingUnit(fs unix.Statfs_t) uint64 {
	return uint64(fs.Bsize)
}
