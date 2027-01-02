// Package timeline records local disk observations. No evidence in this
// package authorizes an action or identifies an authenticated owner.
package timeline

import (
	"crypto/sha256"
	"fmt"
	"math"
	"regexp"
	"slices"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

const (
	maxChanges = 64
	maxVolumes = 64 // at most one crossing per device
)

var opaque = regexp.MustCompile("^[0-9a-f]{32}$")

func digest(v any) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(v))))[:32] }

type Process struct {
	PID   int   `json:"pid"`
	Start int64 `json:"start_us"`
}

func (p Process) valid() bool { return p.PID > 1 && p.PID <= 1<<30 && p.Start > 0 }

type Task struct {
	Trigger string `json:"trigger"`
	Task    string `json:"task"`
	Session string `json:"session"`
	Actor   string `json:"actor"`
	Project string `json:"project"`
	Process
	Root *Process `json:"root,omitempty"`
}

func (t Task) valid() bool {
	return t.Process.valid() && (t.Root == nil || t.Root.valid()) && opaque.MatchString(t.Trigger) && opaque.MatchString(t.Task) && opaque.MatchString(t.Session) && opaque.MatchString(t.Actor) && opaque.MatchString(t.Project)
}

// Lineage starts with the worker and ends at the declared ancestor.
// Without a root the collector checks only the worker.
func (t Task) validLineage(line []Process) bool {
	if len(line) == 0 || len(line) > 8 || line[0] != t.Process {
		return false
	}
	if t.Root == nil {
		return len(line) == 1
	}
	if len(line) < 2 || line[len(line)-1] != *t.Root {
		return false
	}
	seen := map[int]bool{}
	for i, p := range line {
		if !p.valid() || seen[p.PID] || i > 0 && p.Start > line[i-1].Start {
			return false
		}
		seen[p.PID] = true
	}
	return true
}

type Evidence struct {
	Task
	DescriptorAt time.Time `json:"descriptor_at"`
	Lineage      []Process `json:"lineage"`
}

func (e Evidence) compatible(observed time.Time) bool {
	return e.Start <= observed.UnixMicro() && !e.DescriptorAt.Before(observed)
}

type Scope struct {
	Slot   int    `json:"slot"`
	Kind   string `json:"kind"`
	ID     string `json:"id,omitempty"`
	Device uint64 `json:"device,omitempty"`
	Bytes  *int64 `json:"allocated_bytes"`
	Gap    string `json:"gap,omitempty"`
	Root   string `json:"root_id,omitempty"`
}
type Change struct {
	ObservedAt time.Time `json:"observed_at"`
	File       string    `json:"file"`
	Device     uint64    `json:"device"`
	Slot       int       `json:"slot"`
	Before     int64     `json:"before_bytes"`
	After      int64     `json:"after_bytes"`
	Delta      int64     `json:"delta_bytes"`
	Writer     string    `json:"writer_evidence"`
	// One-based index into this frame's checked task list.
	Link int `json:"task_link,omitempty"`
}
type Volume struct {
	Device    uint64 `json:"device"`
	ID        string `json:"volume"`
	Available uint64 `json:"available_bytes"`
}
type Crossing struct {
	ID     string    `json:"incident"`
	Device uint64    `json:"device"`
	Start  time.Time `json:"start"`
	Lost   uint64    `json:"lost_bytes"`
}
type Frame struct {
	FilesOnly bool       `json:"files_only,omitempty"`
	At        time.Time  `json:"at"`
	Boot      string     `json:"boot"`
	Volumes   []Volume   `json:"volumes,omitempty"`
	Alerts    []Crossing `json:"alerts,omitempty"`
	Scopes    []Scope    `json:"scopes,omitempty"`
	Tasks     []Evidence `json:"declared_tasks,omitempty"`
	Changes   []Change   `json:"changes,omitempty"`
	Gaps      []string   `json:"gaps,omitempty"`
}

func (a Crossing) startIndex(prior []Frame) (int, bool) {
	return slices.BinarySearchFunc(prior, a.Start, func(f Frame, t time.Time) int { return f.At.Compare(t) })
}

func (f Frame) writerGap() bool {
	return slices.Contains(f.Gaps, "descriptor_gap") || slices.Contains(f.Gaps, "identity_unverified")
}

func (f Frame) unverifiedLinks() bool {
	return f.writerGap() && slices.ContainsFunc(f.Changes, func(c Change) bool { return c.Link != 0 })
}

// New frames must omit links that queries suppress in older recordings.
func (f Frame) valid() bool {
	return f.validWith(nil, make(map[string]bool)) && !f.unverifiedLinks()
}

// Share the incident index across a read so every ID has a single lookup result.
func (f Frame) validWith(prior []Frame, incidents map[string]bool) bool {
	if f.At.UnixMicro() <= 0 || !opaque.MatchString(f.Boot) || len(f.Tasks) > 8 || len(f.Scopes) > 8 || len(f.Changes) > maxChanges || len(f.Gaps) > 16 || len(f.Volumes) > maxVolumes || len(f.Alerts) > maxVolumes {
		return false
	}
	if f.FilesOnly && (len(f.Volumes) != 0 || len(f.Alerts) != 0) {
		return false
	}
	volumes := map[uint64]Volume{}
	for _, v := range f.Volumes {
		if _, duplicate := volumes[v.Device]; duplicate || v.Device == 0 || !opaque.MatchString(v.ID) {
			return false
		}
		volumes[v.Device] = v
	}
	for _, a := range f.Alerts {
		end, ok := volumes[a.Device]
		if !ok || incidents[a.ID] || !opaque.MatchString(a.ID) {
			return false
		}
		if !monitor.ExceedsLossLimit(a.Lost) || a.Lost > math.MaxUint64-end.Available {
			return false
		}
		if a.Start.UnixMicro() <= 0 || !a.Start.Before(f.At) || f.At.Sub(a.Start) > 15*time.Minute {
			return false
		}
		// G can report a crossing whose baseline was never recorded
		// here. When both readings survive, their difference is exact.
		if i, found := a.startIndex(prior); found && prior[i].Boot == f.Boot {
			base := volume(prior[i], a.Device)
			if base.ID == end.ID && base.Available != end.Available+a.Lost {
				return false
			}
		}
		delete(volumes, a.Device)
		incidents[a.ID] = true
	}
	devices := map[int]uint64{}
	remaining := map[int]int64{}
	for i, s := range f.Scopes {
		if _, duplicate := devices[s.Slot]; duplicate || s.Slot < 1 || s.Slot > 8 || !policy.ValidLossKind(s.Kind) {
			return false
		}
		devices[s.Slot] = s.Device
		if s.Bytes == nil {
			if s.ID != "" || s.Root != "" || s.Device != 0 {
				return false
			}
			switch s.Gap {
			case "timeout", "incomplete", "budget_exhausted", "blocked":
			default:
				return false
			}
			continue
		}
		if s.Gap != "" && s.Gap != "protected_excluded" || s.Device == 0 || !opaque.MatchString(s.ID) || *s.Bytes < 0 {
			return false
		}
		if s.Root != "" && !opaque.MatchString(s.Root) {
			return false
		}
		// Both IDs include the device. Bind mounts can differ in ID
		// while still referring to the same physical root.
		for _, other := range f.Scopes[:i] {
			if s.ID == other.ID && (s.Root != other.Root || s.Device != other.Device) {
				return false
			}
			if s.Root != "" && s.Root == other.Root && s.Device != other.Device {
				return false
			}
		}
		remaining[s.Slot] = *s.Bytes
	}
	claims := make(map[Process]int)
	for _, e := range f.Tasks {
		if !e.valid() || e.DescriptorAt.UnixMicro() < e.Start || !e.validLineage(e.Lineage) {
			return false
		}
		claims[e.Process]++
	}
	// File already includes the device and inode, independent of slot.
	files := map[string]bool{}
	for _, c := range f.Changes {
		if files[c.File] || !opaque.MatchString(c.File) || c.Device == 0 || devices[c.Slot] != c.Device {
			return false
		}
		files[c.File] = true
		if c.ObservedAt.IsZero() || c.Before < 0 || c.After < 0 || c.Delta == 0 || c.Delta != c.After-c.Before || c.Link < 0 || c.Link > len(f.Tasks) {
			return false
		}
		// Charge each distinct file to its slot. Subtraction keeps the
		// check safe even when the claimed sum would overflow int64.
		if c.After > remaining[c.Slot] {
			return false
		}
		remaining[c.Slot] -= c.After
		if c.Link > 0 {
			task := f.Tasks[c.Link-1]
			if c.After == 0 || claims[task.Process] != 1 || !task.compatible(c.ObservedAt) {
				return false
			}
		}
		if c.Link > 0 && c.Writer != "writable_descriptor" || c.Link == 0 && c.Writer != "unknown" {
			return false
		}
	}
	for _, g := range f.Gaps {
		switch g {
		case "sample_gap":
			if len(f.Changes) != 0 {
				return false
			}
		case "changes_capped":
			if len(f.Changes) != maxChanges {
				return false
			}
		case "no_scopes":
			if len(f.Scopes) != 0 {
				return false
			}
		case "no_task_source", "task_unavailable":
			if len(f.Tasks) != 0 {
				return false
			}
		case "volume_gap":
			if len(f.Volumes) != 0 || f.FilesOnly {
				return false
			}
		case "volumes_capped":
			if len(f.Volumes) != maxVolumes {
				return false
			}
		case "alerts_capped":
			if len(f.Alerts) != maxVolumes || !slices.Contains(f.Gaps, "volumes_capped") {
				return false
			}
		case "identity_unverified", "descriptor_gap", "timing_unverified", "ambiguous", "baseline", "partial", "recovered":
		default:
			return false
		}
	}
	return true
}
