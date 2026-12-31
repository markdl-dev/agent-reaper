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
		Statfs:       statfs,
		ReadFile:     os.ReadFile,
		Sleep:        sleepCtx,
		Now:          time.Now,
		CPUs:         runtime.NumCPU,
	}
}

func openVolume(path string, _ unix.Stat_t) (int, error) {
	return unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
}

func accountingUnit(fs unix.Statfs_t) uint64 {
	// Linux counts fragments. Bsize describes preferred I/O size.
	if fs.Frsize <= 0 {
		return 0
	}
	return uint64(fs.Frsize)
}
