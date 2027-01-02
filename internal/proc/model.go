// Package proc collects a consistent, read-only snapshot of the host's
// processes. It never signals processes or writes files.
package proc

import (
	"context"
	"strings"
	"time"
)

// Identity is the stable key of a process observation (data-model.md Identity).
type Identity struct {
	PID        int
	StartTime  time.Time
	UID        int
	Executable string
}

// SameProcess reports whether two observations refer to the same process.
// Executable is compared only when both sides know it.
func (a Identity) SameProcess(b Identity) bool {
	if a.PID != b.PID || !a.StartTime.Equal(b.StartTime) || a.UID != b.UID {
		return false
	}
	if a.Executable != "" && b.Executable != "" && a.Executable != b.Executable {
		return false
	}
	return true
}

// State is the scheduler state of a process.
type State string

// Process states.
const (
	StateRunning  State = "running"
	StateSleeping State = "sleeping"
	StateStopped  State = "stopped"
	StateZombie   State = "zombie"
	StateUnknown  State = "unknown"
)

// AllowlistedEnvValues names the only environment variables whose values may be
// read (constitution Principle VI, spec FR-003). Values are non-secret identifiers.
var AllowlistedEnvValues = map[string]bool{
	"XPC_SERVICE_NAME": true,
}

// Sensitive holds raw values (such as an unredacted argument vector) that are
// used in memory for recognition only. They must never be rendered, logged or
// stored; every formatting and marshalling path yields a fixed placeholder.
type Sensitive []string

// String implements fmt.Stringer.
func (Sensitive) String() string { return "[sensitive]" }

// GoString implements fmt.GoStringer.
func (Sensitive) GoString() string { return "[sensitive]" }

// MarshalJSON never emits the raw values.
func (Sensitive) MarshalJSON() ([]byte, error) { return []byte(`"[sensitive]"`), nil }

// MarshalText never emits the raw values.
func (Sensitive) MarshalText() ([]byte, error) { return []byte("[sensitive]"), nil }

// Process is one observation (data-model.md Observation). Argv is the
// structural, redacted display form; IdentityArgv is raw and never rendered.
type Process struct {
	StartTicks      uint64 `json:"-"` // Linux boot-relative start, independent of wall time
	Identity               // Executable is the raw path; renderers must pass it through redact.Path
	PPID            int
	PGID            int
	Comm            string
	HasTTY          bool
	State           State
	RSSKiB          *int64
	CPUPercent      *float64
	Window          *CounterWindow `json:"-"`
	Argv            []string
	IdentityArgv    Sensitive
	EnvKeys         []string
	LaunchedUnder   string
	ServiceLabel    string
	DetailsReadable bool
	ReadError       string
}

// HasEnvKey reports whether the process environment contains the key name.
func (p *Process) HasEnvKey(k string) bool {
	for _, e := range p.EnvKeys {
		if e == k {
			return true
		}
	}
	return false
}

// Snapshot is a consistent view of the process table.
type Snapshot struct {
	Taken               time.Time
	Platform            string
	SelfPID             int
	CurrentUID          int
	Processes           map[int]*Process
	Changed             map[int]bool // PIDs whose identity changed during collection
	ChangedPPID         map[int]int  // original parent of each changed PID
	LatePPID            map[int]int  // parent of each PID seen only in the second table read
	SamplingWindow      time.Duration
	SamplingAvailable   bool
	SamplingError       string
	ServiceMapAvailable bool
	ServiceMapError     string
	// SubreaperPIDs are processes that adopt orphans (e.g. systemd --user on Linux).
	SubreaperPIDs map[int]bool
}

// Options controls collection.
type Options struct {
	SampleWindow time.Duration
	// Home is used to shorten paths during redaction; empty disables it.
	Home string
}

// Collector produces snapshots.
type Collector interface {
	Collect(ctx context.Context, opt Options) (*Snapshot, error)
}

// SameImage reports whether two reads of the same pid show the same program
// image. An exec keeps pid, start time and uid but changes the executable path
// (and the kernel command name); such a process is a different identity.
// commTrusted is true where the command name is kernel-maintained (darwin
// p_comm changes only on exec); where a process can rename itself (linux
// /proc/self/comm) the name is compared only when executables are unknown.
func SameImage(commBefore, commAfter, exeBefore, exeAfter string, commTrusted bool) bool {
	exeKnown := exeBefore != "" && exeAfter != ""
	if exeKnown && exeBefore != exeAfter {
		return false
	}
	if commTrusted || !exeKnown {
		return commBefore == commAfter
	}
	return true
}

// CPUPercentOver converts a CPU-time delta into percent of one core over the
// actually elapsed wall-clock interval.
func CPUPercentOver(cpu, elapsed time.Duration) float64 {
	if elapsed <= 0 || cpu <= 0 {
		return 0
	}
	return float64(cpu) / float64(elapsed) * 100
}

// Ancestors returns the live ancestor chain of pid, nearest first, stopping at
// pid 1, a missing parent, or a cycle.
func (s *Snapshot) Ancestors(pid int) []*Process {
	var out []*Process
	seen := map[int]bool{pid: true}
	p := s.Processes[pid]
	for p != nil && p.PPID > 0 && !seen[p.PPID] {
		seen[p.PPID] = true
		parent := s.Processes[p.PPID]
		if parent == nil {
			break
		}
		out = append(out, parent)
		if parent.PID == 1 {
			break
		}
		p = parent
	}
	return out
}

// Children returns direct children of pid.
func (s *Snapshot) Children(pid int) []*Process {
	var out []*Process
	for _, p := range s.Processes {
		if p.PPID == pid && p.PID != pid {
			out = append(out, p)
		}
	}
	return out
}

// Descendants returns all descendants of pid.
func (s *Snapshot) Descendants(pid int) []*Process {
	var out []*Process
	queue := []int{pid}
	seen := map[int]bool{pid: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range s.Children(cur) {
			if seen[c.PID] {
				continue
			}
			seen[c.PID] = true
			out = append(out, c)
			queue = append(queue, c.PID)
		}
	}
	return out
}

// TicksToDurationHz converts clock ticks at hz to a duration without
// overflowing for very long uptimes.
func TicksToDurationHz(ticks, hz uint64) time.Duration {
	if hz == 0 {
		return 0
	}
	return time.Duration(ticks/hz)*time.Second + time.Duration(ticks%hz)*time.Second/time.Duration(hz)
}

// NormalizeLinuxExe removes the " (deleted)" suffix Linux appends to
// /proc/<pid>/exe when the running executable has been unlinked.
func NormalizeLinuxExe(exe string) string { return strings.TrimSuffix(exe, " (deleted)") }
