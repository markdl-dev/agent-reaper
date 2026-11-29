//go:build linux

package proc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// ReadIdentity reads pid's current identity from /proc. A missing process
// returns ErrGone; an unreadable executable is an error.
func ReadIdentity(pid int) (*LiveIdentity, error) {
	c := linuxCollector{root: "/proc"}
	dir := filepath.Join(c.root, strconv.Itoa(pid))
	b, err := os.ReadFile(filepath.Join(dir, "stat"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrGone
	}
	if err != nil {
		return nil, err
	}
	e, err := parseStat(b)
	if err != nil {
		return nil, err
	}
	boot, err := c.bootTime()
	if err != nil {
		return nil, err
	}
	uid, err := readUID(filepath.Join(dir, "status"))
	if err != nil {
		return nil, err
	}
	id := &LiveIdentity{PID: pid, PPID: e.ppid, PGID: e.pgid, UID: uid, StartTime: boot.Add(ticksToDuration(e.startTicks)), Comm: e.comm, State: e.state}
	if e.state == StateZombie {
		return id, nil
	}
	exe, err := readExe(filepath.Join(dir, "exe"))
	if err != nil {
		return nil, fmt.Errorf("process %d executable unreadable: %w", pid, err)
	}
	id.Exe = exe
	return id, nil
}

// ReadTableLite reads every process's table identity (no executable).
func ReadTableLite() (map[int]LiveIdentity, error) {
	c := linuxCollector{root: "/proc"}
	boot, err := c.bootTime()
	if err != nil {
		return nil, err
	}
	t, err := c.readStats()
	if err != nil {
		return nil, err
	}
	out := make(map[int]LiveIdentity, len(t))
	for pid, e := range t {
		uid, err := readUID(filepath.Join(c.root, strconv.Itoa(pid), "status"))
		if err != nil {
			continue
		}
		out[pid] = LiveIdentity{PID: pid, PPID: e.ppid, PGID: e.pgid, UID: uid, StartTime: boot.Add(ticksToDuration(e.startTicks)), Comm: e.comm, State: e.state}
	}
	return out, nil
}
