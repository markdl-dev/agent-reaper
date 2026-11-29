//go:build darwin

package monitor

import (
	"os"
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
