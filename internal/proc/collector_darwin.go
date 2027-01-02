//go:build darwin

package proc

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// darwin p_stat values (sys/proc.h).
const (
	sIDL  = 1
	sRUN  = 2
	sSLP  = 3
	sSTOP = 4
	sZOMB = 5
)

type tableEntry struct {
	pid, ppid, pgid, uid int
	start                time.Time
	comm                 string
	tty                  bool
	state                State
}

// NewCollector returns the platform collector.
func NewCollector() Collector { return darwinCollector{} }

type darwinCollector struct{}

func readTable() (map[int]tableEntry, error) {
	kps, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, fmt.Errorf("sysctl kern.proc.all: %w", err)
	}
	out := make(map[int]tableEntry, len(kps))
	for i := range kps {
		e := entryFromKinfo(&kps[i])
		if e.pid < 0 {
			continue
		}
		out[e.pid] = e
	}
	return out, nil
}

// entryFromKinfo converts one kinfo_proc record.
func entryFromKinfo(k *unix.KinfoProc) tableEntry {
	st := StateUnknown
	switch k.Proc.P_stat {
	case sRUN, sIDL:
		st = StateRunning
	case sSLP:
		st = StateSleeping
	case sSTOP:
		st = StateStopped
	case sZOMB:
		st = StateZombie
	}
	return tableEntry{
		pid:   int(k.Proc.P_pid),
		ppid:  int(k.Eproc.Ppid),
		pgid:  int(k.Eproc.Pgid),
		uid:   int(k.Eproc.Ucred.Uid),
		start: time.Unix(int64(k.Proc.P_starttime.Sec), int64(k.Proc.P_starttime.Usec)*1000),
		comm:  unix.ByteSliceToString(k.Proc.P_comm[:]),
		tty:   k.Eproc.Tdev != -1,
		state: st,
	}
}

func (darwinCollector) Collect(ctx context.Context, opt Options) (*Snapshot, error) {
	r := redact.New(opt.Home)
	t0, err := readTable()
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{
		Taken:          time.Now(),
		Platform:       "darwin",
		SelfPID:        os.Getpid(),
		CurrentUID:     os.Getuid(),
		Processes:      map[int]*Process{},
		Changed:        map[int]bool{},
		ChangedPPID:    map[int]int{},
		LatePPID:       map[int]int{},
		SamplingWindow: opt.SampleWindow,
		SubreaperPIDs:  map[int]bool{},
	}

	for pid, e := range t0 {
		p := &Process{
			Identity: Identity{PID: pid, StartTime: e.start, UID: e.uid},
			PPID:     e.ppid, PGID: e.pgid, Comm: e.comm, HasTTY: e.tty, State: e.state,
		}
		if e.uid != snap.CurrentUID {
			p.ReadError = "owned by another user"
		} else if buf, err := unix.SysctlRaw("kern.procargs2", pid); err != nil {
			p.ReadError = "process details unreadable: " + err.Error()
		} else if pa, err := ParseProcArgs2(buf); err != nil {
			p.ReadError = "process details malformed: " + err.Error()
		} else {
			p.Executable = pa.Executable // raw; redacted only when rendered
			p.Argv = r.ArgvFor(pa.Executable, pa.Argv)
			p.IdentityArgv = Sensitive(pa.Argv)
			p.EnvKeys = pa.EnvKeys
			if v := pa.EnvIDs["XPC_SERVICE_NAME"]; v != "" && v != "0" {
				p.LaunchedUnder = r.String(v) // process-controlled value: sanitise + redact
			}
			p.DetailsReadable = true
		}
		if p.Executable == "" {
			p.Executable = e.comm
		}
		snap.Processes[pid] = p
	}

	if opt.SampleWindow > 0 {
		s1, err1 := psSample(ctx)
		begin := time.Now()
		first := awakeNow()
		var s2 map[int]sample
		var err2 error
		var elapsed, last time.Duration
		if err1 == nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(opt.SampleWindow):
			}
			s2, err2 = psSample(ctx)
			last = awakeNow()
			elapsed = time.Since(begin)
		}
		switch {
		case err1 != nil:
			snap.SamplingError = err1.Error()
		case err2 != nil:
			snap.SamplingError = err2.Error()
		default:
			snap.SamplingAvailable = true
			for pid, p := range snap.Processes {
				a, okA := s1[pid]
				b, okB := s2[pid]
				if okA && okB {
					p.Window = &CounterWindow{Counter{first, a.CPU, a.RSSKiB}, Counter{last, b.CPU, b.RSSKiB}}
					rss := b.RSSKiB
					cpu := CPUPercentOver(b.CPU-a.CPU, elapsed)
					p.RSSKiB, p.CPUPercent = &rss, &cpu
				}
			}
		}
	} else {
		snap.SamplingError = "sampling disabled"
		if s, err := psSample(ctx); err == nil {
			for pid, p := range snap.Processes {
				if v, ok := s[pid]; ok {
					rss := v.RSSKiB
					p.RSSKiB = &rss
				}
			}
		}
	}

	if out, err := runHelper(ctx, "launchctl", "list"); err != nil {
		snap.ServiceMapError = err.Error()
	} else if m, err := parseLaunchctlList(out); err != nil {
		snap.ServiceMapError = err.Error()
	} else {
		snap.ServiceMapAvailable = true
		for pid, label := range m {
			if p := snap.Processes[pid]; p != nil {
				p.ServiceLabel = label
			}
		}
	}

	// Second identity read brackets all detail reads (spec FR-002).
	t1, err := readTable()
	if err != nil {
		return nil, err
	}
	for pid, e := range t1 {
		if _, seen := t0[pid]; !seen {
			snap.LatePPID[pid] = e.ppid // started during collection: not inspected
		}
	}
	for pid, p := range snap.Processes {
		e, ok := t1[pid]
		if !ok {
			delete(snap.Processes, pid)
			continue
		}
		exeBefore, exeAfter := "", ""
		revalidated := true
		if p.DetailsReadable {
			exeBefore = p.Executable
			revalidated = false
			if buf, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
				if pa, err := ParseProcArgs2(buf); err == nil {
					exeAfter, revalidated = pa.Executable, true
				}
			}
		}
		// A failed executable re-read cannot confirm the image: fail closed.
		if !revalidated || e.uid != p.UID || !e.start.Equal(p.StartTime) || !SameImage(p.Comm, e.comm, exeBefore, exeAfter, true) {
			delete(snap.Processes, pid)
			snap.Changed[pid] = true
			snap.ChangedPPID[pid] = p.PPID
			snap.LatePPID[pid] = e.ppid // the replacement is an uninspected process too
			continue
		}
		// Parent and state may legitimately change; keep the later view.
		p.PPID, p.PGID, p.State, p.HasTTY = e.ppid, e.pgid, e.state, e.tty
	}
	return snap, nil
}

func psSample(ctx context.Context) (map[int]sample, error) {
	out, err := runHelper(ctx, "ps", "-axo", "pid=,rss=,time=")
	if err != nil {
		return nil, err
	}
	return parsePSSamples(out)
}
