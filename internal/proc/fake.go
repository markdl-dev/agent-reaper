package proc

import (
	"context"
	"time"
)

// FakeCollector returns a fixed snapshot; used by tests of higher layers.
type FakeCollector struct {
	Snap *Snapshot
	Err  error
}

// Collect implements Collector.
func (f FakeCollector) Collect(context.Context, Options) (*Snapshot, error) {
	return f.Snap, f.Err
}

// FakeProcess is a terse constructor for test processes.
func FakeProcess(pid, ppid, uid int, exe string, argv []string, env ...string) *Process {
	idle := 0.0
	rss := int64(1024)
	return &Process{
		Identity:        Identity{PID: pid, StartTime: time.Unix(1_700_000_000, 0), UID: uid, Executable: exe},
		PPID:            ppid,
		PGID:            pid,
		Comm:            exe,
		State:           StateSleeping,
		RSSKiB:          &rss,
		CPUPercent:      &idle,
		Argv:            argv,
		IdentityArgv:    Sensitive(argv),
		EnvKeys:         env,
		DetailsReadable: true,
	}
}

// NewFakeSnapshot builds a snapshot from processes with full capabilities.
func NewFakeSnapshot(self, uid int, now time.Time, ps ...*Process) *Snapshot {
	s := &Snapshot{
		Taken: now, Platform: "darwin", SelfPID: self, CurrentUID: uid,
		Processes: map[int]*Process{}, Changed: map[int]bool{}, ChangedPPID: map[int]int{}, LatePPID: map[int]int{},
		SamplingWindow: time.Second, SamplingAvailable: true, ServiceMapAvailable: true,
		SubreaperPIDs: map[int]bool{},
	}
	for _, p := range ps {
		s.Processes[p.PID] = p
	}
	return s
}
