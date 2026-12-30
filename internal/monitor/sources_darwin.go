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
		Statfs:       statfs,
		ReadFile:     os.ReadFile,
		Sleep:        sleepCtx,
		Now:          time.Now,
		CPUs:         runtime.NumCPU,
	}
}

func accountingUnit(fs unix.Statfs_t) uint64 {
	return uint64(fs.Bsize)
}
