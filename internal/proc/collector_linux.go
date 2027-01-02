//go:build linux

package proc

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// clkTck is USER_HZ, fixed at 100 on all mainstream Linux ABIs.
const clkTck = 100

// NewCollector returns the platform collector.
func NewCollector() Collector { return linuxCollector{root: "/proc"} }

type linuxCollector struct{ root string }

type statEntry struct {
	pid, ppid, pgid int
	state           State
	tty             bool
	startTicks      uint64
	cpuTicks        uint64
	countersOK      bool
	rssPages        int64
	comm            string
}

func parseStat(b []byte) (statEntry, error) {
	var e statEntry
	open := bytes.IndexByte(b, '(')
	closeIdx := bytes.LastIndexByte(b, ')')
	if open < 0 || closeIdx < open {
		return e, fmt.Errorf("malformed stat")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b[:open])))
	if err != nil {
		return e, err
	}
	e.pid, e.comm = pid, string(b[open+1:closeIdx])
	f := strings.Fields(string(b[closeIdx+1:]))
	if len(f) < 22 {
		return e, fmt.Errorf("short stat")
	}
	switch f[0] {
	case "R":
		e.state = StateRunning
	case "S", "D", "I":
		e.state = StateSleeping
	case "T", "t":
		e.state = StateStopped
	case "Z", "X":
		e.state = StateZombie
	default:
		e.state = StateUnknown
	}
	e.ppid, _ = strconv.Atoi(f[1])
	e.pgid, _ = strconv.Atoi(f[2])
	tty, _ := strconv.Atoi(f[4])
	e.tty = tty != 0
	ut, uerr := strconv.ParseUint(f[11], 10, 64)
	st, serr := strconv.ParseUint(f[12], 10, 64)
	e.cpuTicks = ut + st
	e.startTicks, _ = strconv.ParseUint(f[19], 10, 64)
	rss, rerr := strconv.ParseInt(f[21], 10, 64)
	e.rssPages = rss
	e.countersOK = uerr == nil && serr == nil && rerr == nil && e.cpuTicks >= ut
	return e, nil
}

func (c linuxCollector) bootTime() (time.Time, error) {
	b, err := os.ReadFile(filepath.Join(c.root, "stat"))
	if err != nil {
		return time.Time{}, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, err
			}
			return time.Unix(n, 0), nil
		}
	}
	return time.Time{}, fmt.Errorf("btime not found")
}

func (c linuxCollector) readStats() (map[int]statEntry, error) {
	ents, err := os.ReadDir(c.root)
	if err != nil {
		return nil, err
	}
	out := map[int]statEntry{}
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.root, d.Name(), "stat"))
		if err != nil {
			continue
		}
		if e, err := parseStat(b); err == nil && e.pid == pid {
			out[pid] = e
		}
	}
	return out, nil
}

func readUID(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return -1, err
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "Uid:"); ok {
			f := strings.Fields(v)
			if len(f) >= 2 {
				return strconv.Atoi(f[1]) // effective uid
			}
		}
	}
	return -1, fmt.Errorf("uid not found")
}

func (c linuxCollector) Collect(ctx context.Context, opt Options) (*Snapshot, error) {
	r := redact.New(opt.Home)
	boot, err := c.bootTime()
	if err != nil {
		return nil, fmt.Errorf("boot time: %w", err)
	}
	pageKiB := int64(os.Getpagesize() / 1024)
	t0, err := c.readStats()
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{
		Taken:           time.Now(),
		Platform:        "linux",
		SelfPID:         os.Getpid(),
		CurrentUID:      os.Getuid(),
		Processes:       map[int]*Process{},
		Changed:         map[int]bool{},
		ChangedPPID:     map[int]int{},
		LatePPID:        map[int]int{},
		SamplingWindow:  opt.SampleWindow,
		ServiceMapError: "service-manager membership is not available on linux",
		SubreaperPIDs:   map[int]bool{},
	}
	startOf := func(e statEntry) time.Time { return boot.Add(ticksToDuration(e.startTicks)) }
	exeRead := map[int]bool{}
	for pid, e := range t0 {
		dir := filepath.Join(c.root, strconv.Itoa(pid))
		uid, err := readUID(filepath.Join(dir, "status"))
		if err != nil {
			continue
		}
		p := &Process{
			Identity:   Identity{PID: pid, StartTime: startOf(e), UID: uid},
			StartTicks: e.startTicks,
			PPID:       e.ppid, PGID: e.pgid, Comm: e.comm, HasTTY: e.tty, State: e.state,
		}
		rss := e.rssPages * pageKiB
		p.RSSKiB = &rss
		if uid != snap.CurrentUID {
			p.ReadError = "owned by another user"
		} else {
			// Read the executable first; the second identity read re-reads it,
			// so an exec during the cmdline/environ reads is detected.
			exe, err3 := readExe(filepath.Join(dir, "exe"))
			cmd, err1 := os.ReadFile(filepath.Join(dir, "cmdline"))
			env, err2 := os.ReadFile(filepath.Join(dir, "environ"))
			// Keep every field that was read; details are complete only when all were.
			if err3 == nil {
				p.Executable = exe // raw; redacted only when rendered
				exeRead[pid] = true
			}
			if err1 == nil {
				raw := splitNUL(cmd)
				p.Argv = r.ArgvFor(exe, raw)
				p.IdentityArgv = Sensitive(raw)
			}
			switch {
			case err3 != nil:
				p.ReadError = "executable unreadable: " + err3.Error()
			case err1 != nil:
				p.ReadError = "process details unreadable: " + err1.Error()
			case err2 != nil:
				p.ReadError = "process environment unreadable: " + err2.Error()
			default:
				for _, kv := range splitNUL(env) {
					if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
						p.EnvKeys = append(p.EnvKeys, strings.Clone(k)) // never retain the value's allocation
						if k == "XPC_SERVICE_NAME" && v != "" && v != "0" {
							p.LaunchedUnder = r.String(v) // process-controlled value: sanitise + redact
						}
					}
				}
				p.DetailsReadable = true
			}
		}
		if p.Executable == "" {
			p.Executable = e.comm
		}
		if e.comm == "systemd" && e.pid != 1 {
			snap.SubreaperPIDs[pid] = true
		}
		snap.Processes[pid] = p
	}

	var cpu0 map[int]statEntry
	var begin time.Time
	var first time.Duration
	if opt.SampleWindow > 0 {
		cpu0, err = c.readStats() // fresh counters taken after all detail reads
		if err != nil {
			return nil, err
		}
		begin = time.Now()
		first = awakeNow()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(opt.SampleWindow):
		}
		snap.SamplingAvailable = true
	} else {
		snap.SamplingError = "sampling disabled"
	}
	t1, err := c.readStats()
	last := awakeNow()
	if err != nil {
		return nil, err
	}
	for pid, e := range t1 {
		if _, seen := t0[pid]; !seen {
			snap.LatePPID[pid] = e.ppid // started during collection: not inspected
		}
	}
	elapsed := time.Since(begin)
	for pid, p := range snap.Processes {
		e, ok := t1[pid]
		if !ok {
			delete(snap.Processes, pid)
			continue
		}
		uidAfter, uerr := readUID(filepath.Join(c.root, strconv.Itoa(pid), "status"))
		if uerr != nil { // exited between reads: gone, not changed
			delete(snap.Processes, pid)
			continue
		}
		exeBefore, exeAfter := "", ""
		revalidated := true
		if exeRead[pid] {
			exeBefore = p.Executable
			var rerr error
			exeAfter, rerr = readExe(filepath.Join(c.root, strconv.Itoa(pid), "exe"))
			revalidated = rerr == nil // cannot confirm the image: fail closed
		}
		if !revalidated || uidAfter != p.UID || !startOf(e).Equal(p.StartTime) || !SameImage(p.Comm, e.comm, exeBefore, exeAfter, false) {
			delete(snap.Processes, pid)
			snap.Changed[pid] = true
			snap.ChangedPPID[pid] = p.PPID
			snap.LatePPID[pid] = e.ppid // the replacement is an uninspected process too
			continue
		}
		if b, ok := cpu0[pid]; ok && opt.SampleWindow > 0 {
			if b.startTicks == e.startTicks && e.startTicks > 0 && b.countersOK && e.countersOK {
				p.Window = &CounterWindow{Counter{first, ticksToDuration(b.cpuTicks), b.rssPages * pageKiB}, Counter{last, ticksToDuration(e.cpuTicks), e.rssPages * pageKiB}}
			}
			var delta time.Duration
			if e.cpuTicks > b.cpuTicks {
				delta = ticksToDuration(e.cpuTicks - b.cpuTicks)
			}
			cpu := CPUPercentOver(delta, elapsed)
			p.CPUPercent = &cpu
		}
		p.PPID, p.PGID, p.State, p.HasTTY = e.ppid, e.pgid, e.state, e.tty
	}
	return snap, nil
}

func splitNUL(b []byte) []string {
	b = bytes.TrimRight(b, "\x00")
	if len(b) == 0 {
		return nil
	}
	parts := bytes.Split(b, []byte{0})
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = string(p)
	}
	return out
}

func ticksToDuration(ticks uint64) time.Duration { return TicksToDurationHz(ticks, clkTck) }

// readExe reads /proc/<pid>/exe, removing the " (deleted)" suffix Linux adds
// when the running executable has been unlinked (e.g. after an upgrade).
func readExe(path string) (string, error) {
	exe, err := os.Readlink(path)
	return NormalizeLinuxExe(exe), err
}
