//go:build linux

package monitor

import (
	"errors"
	"os"
	"runtime"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// DefaultSources returns the read-only Linux sources (research R4, R5).
func DefaultSources() Sources {
	unsupported := errors.New("sysctl not available on Linux")
	return Sources{
		GOOS:         "linux",
		GOARCH:       runtime.GOARCH,
		SysctlRaw:    func(string) ([]byte, error) { return nil, unsupported },
		SysctlUint64: func(string) (uint64, error) { return 0, unsupported },
		SysctlUint32: func(string) (uint32, error) { return 0, unsupported },
		Helper:       proc.RunTrustedHelper,
		Statfs: func(path string) (FSInfo, error) {
			var st unix.Statfs_t
			if err := unix.Statfs(path, &st); err != nil {
				return FSInfo{}, err
			}
			bs := uint64(st.Bsize)
			var ps unix.Stat_t
			if err := unix.Stat(path, &ps); err != nil {
				return FSInfo{}, err
			}
			return FSInfo{Total: st.Blocks * bs, Free: st.Bfree * bs, Avail: st.Bavail * bs, Dev: uint64(ps.Dev)}, nil
		},
		ReadFile: os.ReadFile,
		Sleep:    sleepCtx,
		Now:      time.Now,
		CPUs:     runtime.NumCPU,
	}
}
