package timeline

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"golang.org/x/sys/unix"
)

type Pass struct {
	Finished  time.Time
	Scopes    []monitor.LossScope
	Files     []map[hygiene.FileID]hygiene.FileObservation
	Protected []bool
	Recovered []int
}

type Tracker struct {
	Source   string
	BootID   func() string
	last     Pass
	boot     string
	tasks    []Evidence
	coverage []Scope
	gaps     []string
}

func (f *Frame) gap(reason string) {
	if !slices.Contains(f.Gaps, reason) {
		f.Gaps = append(f.Gaps, reason)
	}
}

func declarationKey(key string, depth int) bool {
	switch key {
	case "pid", "start_us":
		return depth == 1 || depth == 2
	case "trigger", "task", "session", "actor", "project", "root":
		return depth == 1
	}
	return false
}

// Reject duplicate fields, including case variants that encoding/json
// would silently merge. The only nested object allowed is a root.
func uniqueKeys(d *json.Decoder, depth int) bool {
	token, err := d.Token()
	if err != nil || depth > 3 || token == nil {
		return false
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		if delim == '{' {
			name, err := d.Token()
			key, ok := name.(string)
			if err != nil || !ok || !declarationKey(key, depth) || seen[key] {
				return false
			}
			seen[key] = true
		}
		if !uniqueKeys(d, depth+1) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}

func declarations(path string) ([]Task, bool) {
	return readDeclarations(path, os.Lstat)
}

func readDeclarations(path string, lstat func(string) (os.FileInfo, error)) ([]Task, bool) {
	if !filepath.IsAbs(path) || state.CheckPrivateFile(path) != nil {
		return nil, false
	}
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !state.PrivateSingleLink(st) || st.Size() > 4096 {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, false
	}
	var tasks []Task
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if !uniqueKeys(json.NewDecoder(bytes.NewReader(b)), 0) || d.Decode(&tasks) != nil || d.Decode(new(any)) != io.EOF || len(tasks) == 0 || len(tasks) > 8 {
		return nil, false
	}
	for _, t := range tasks {
		if !t.valid() {
			return nil, false
		}
	}
	current, err := lstat(path)
	if err != nil || !os.SameFile(st, current) || !state.PrivateSingleLink(current) ||
		st.Size() != current.Size() || !st.ModTime().Equal(current.ModTime()) {
		return nil, false
	}
	return tasks, true
}

func chain(t Task) []Process {
	var out []Process
	pid := t.PID
	for len(out) < 8 {
		p, parent, ok := identify(pid)
		if !ok || len(out) == 0 && p != t.Process || len(out) > 0 && p.Start > out[len(out)-1].Start {
			return nil
		}
		out = append(out, p)
		if t.Root == nil || p == *t.Root {
			if !t.validLineage(out) {
				return nil
			}
			return out
		}
		pid = parent
	}
	return nil
}

// SameBoot compares fresh host evidence with the frame's opaque boot ID.
func (t *Tracker) SameBoot(f *Frame) bool {
	if t.BootID == nil {
		return false
	}
	boot := t.BootID()
	return boot != "" && digest(boot) == f.Boot
}

func (t *Tracker) links(ctx context.Context, f *Frame) map[hygiene.FileID]int {
	if t.Source == "" {
		f.gap("no_task_source")
		return nil
	}
	tasks, ok := declarations(t.Source)
	if !ok {
		f.gap("task_unavailable")
		return nil
	}
	// A descriptor can close between reads. Count all declarations
	// before checking which processes still have writable handles.
	claims := make(map[Process]int)
	for _, task := range tasks {
		claims[task.Process]++
		if claims[task.Process] > 1 {
			f.gap("ambiguous")
		}
	}
	links := map[hygiene.FileID]int{}
	for _, task := range tasks {
		if ctx.Err() != nil {
			f.gap("descriptor_gap")
			break
		}
		if !t.SameBoot(f) {
			f.gap("identity_unverified")
			continue
		}
		before := chain(task)
		if len(before) == 0 {
			f.gap("identity_unverified")
			continue
		}
		ids, ok := writable(ctx, task.PID)
		descriptorAt := time.Now().UTC()
		if !ok {
			f.gap("descriptor_gap")
			continue
		}
		if !slices.Equal(before, chain(task)) || !t.SameBoot(f) {
			f.gap("identity_unverified")
			continue
		}
		f.Tasks = append(f.Tasks, Evidence{Task: task, Lineage: before, DescriptorAt: descriptorAt})
		for id, single := range ids {
			_, seen := links[id]
			if seen {
				f.gap("ambiguous")
			}
			if !seen && single && claims[task.Process] == 1 {
				links[id] = len(f.Tasks)
			} else {
				links[id] = 0
			}
		}
	}
	// Even a single failed vnode lookup could hide another writer.
	// Keep verified task identities, but require coverage of every
	// declaration before assigning a file to any one of them.
	if f.writerGap() {
		return nil
	}
	return links
}

// Only comparable complete passes establish creation or disappearance.
// Repeated observations across overlapping slots yield just one change.
func (t *Tracker) Observe(ctx context.Context, f *Frame, p Pass) bool {
	if t.boot != f.Boot || slices.Contains(f.Gaps, "sample_gap") {
		t.last = Pass{}
		t.boot = f.Boot
	}
	if len(p.Scopes) == 0 {
		f.gap("no_scopes")
	}
	if len(p.Recovered) > 0 {
		f.gap("recovered")
	}
	links := t.links(ctx, f)
	comparable := make([]bool, len(p.Scopes))
	for i, s := range p.Scopes {
		r := Scope{Slot: i + 1, Kind: s.Kind, Gap: s.Gap, Device: s.Device, Bytes: s.Bytes}
		if s.Bytes != nil {
			r.ID = digest(s.Stamp)
			if s.Root != "" {
				r.Root = digest(s.Root)
			}
		}
		if i < len(p.Protected) && p.Protected[i] {
			r.Gap = "protected_excluded"
			f.gap("partial")
		}
		f.Scopes = append(f.Scopes, r)
		if s.Bytes == nil {
			f.gap("partial")
			continue
		}
		if i >= len(t.last.Scopes) || t.last.Scopes[i].Bytes == nil || t.last.Scopes[i].Stamp != s.Stamp || t.last.Scopes[i].Kind != s.Kind || t.last.Scopes[i].Device != s.Device {
			f.gap("baseline")
			continue
		}
		comparable[i] = true
	}
	f.compareFiles(t.last, p, comparable, links)
	// Record the arrival or exit of a short-lived task, even on an
	// otherwise quiet pass. Repeated identical gaps need no extra writes.
	sameTasks := slices.EqualFunc(t.tasks, f.Tasks, func(a, b Evidence) bool {
		return reflect.DeepEqual(a.Task, b.Task) && slices.Equal(a.Lineage, b.Lineage)
	})
	changed := len(f.Changes) > 0 || len(p.Recovered) > 0 || !sameTasks || !reflect.DeepEqual(t.coverage, f.Scopes) || !slices.Equal(t.gaps, f.Gaps)
	t.last, t.tasks, t.gaps, t.coverage = p, f.Tasks, f.Gaps, f.Scopes
	return changed
}

type fileReading struct {
	slot     int // one-based or zero if no measurement
	conflict bool
}

// Even an incomplete walk can disprove absence. Only measured walks
// supply allocation baselines, and only comparable slots can own changes.
type sighting struct {
	latest     fileReading
	comparable fileReading
	paired     fileReading // comparable slot that saw the file on both passes
}

func (p Pass) sightings(comparable []bool, previous *Pass) map[hygiene.FileID]sighting {
	out := make(map[hygiene.FileID]sighting)
	for i, files := range p.Files {
		for id, obs := range files {
			s := out[id]
			if obs.At.IsZero() || p.Scopes[i].Bytes == nil {
				out[id] = s
				continue
			}
			// Only a strictly later reading can resolve conflicting sizes.
			consider := func(best *fileReading) {
				if best.slot != 0 {
					prev := p.Files[best.slot-1][id]
					if obs.At.Equal(prev.At) && obs.Bytes != prev.Bytes {
						best.conflict = true
					}
					if !obs.At.After(prev.At) {
						return
					}
				}
				*best = fileReading{slot: i + 1}
			}
			consider(&s.latest)
			if i < len(comparable) && comparable[i] {
				consider(&s.comparable)
				if previous != nil && !previous.Files[i][id].At.IsZero() {
					consider(&s.paired)
				}
			}
			out[id] = s
		}
	}
	return out
}

// Prefer a continuing slot if it saw the same allocation as the latest
// comparable walk. Never substitute that slot's older baseline.
func (f *Frame) compareFiles(old, now Pass, comparable []bool, links map[hygiene.FileID]int) {
	prior := old.sightings(comparable, nil)
	current := now.sightings(comparable, &old)
	for id, b := range current {
		if b.latest.conflict || b.comparable.conflict {
			f.gap("partial")
			continue
		}
		a, seen := prior[id]
		slot := b.comparable.slot
		if slot == 0 || seen && (a.comparable.slot == 0 || a.latest.conflict) {
			continue
		}
		var before int64
		if seen {
			before = old.Files[a.latest.slot-1][id].Bytes
		}
		obs := now.Files[slot-1][id]
		if b.paired.slot != 0 && !b.paired.conflict {
			if paired := now.Files[b.paired.slot-1][id]; paired.Bytes == obs.Bytes {
				slot, obs = b.paired.slot, paired
			}
		}
		f.addChange(id, slot, before, obs.Bytes, obs.At, links[id])
	}
	for id, a := range prior {
		if _, seen := current[id]; !seen && a.comparable.slot != 0 && !a.latest.conflict {
			f.addChange(id, a.comparable.slot, old.Files[a.latest.slot-1][id].Bytes, 0, now.Finished, 0)
		}
	}
}

func (f *Frame) addChange(id hygiene.FileID, slot int, a, b int64, observed time.Time, link int) {
	if a == b {
		return
	}
	if len(f.Changes) >= maxChanges {
		f.gap("changes_capped")
		return
	}
	c := Change{ObservedAt: observed, Slot: slot, Device: id.Device, File: digest(id), Before: a, After: b, Delta: b - a, Writer: "unknown"}
	if link > 0 && b > 0 {
		if f.Tasks[link-1].compatible(observed) {
			c.Link = link
			c.Writer = "writable_descriptor"
		} else {
			f.gap("timing_unverified")
		}
	}
	f.Changes = append(f.Changes, c)
}

// ParentTask lets a cooperating launcher emit a declaration for its own
// shell or worker before exec. Only these five opaque variables are read.
func ParentTask() (Task, bool) {
	p, _, ok := identify(os.Getppid())
	t := Task{
		Process: p,
		Trigger: os.Getenv("AGENT_REAPER_TRIGGER_ID"),
		Task:    os.Getenv("AGENT_REAPER_TASK_ID"),
		Session: os.Getenv("AGENT_REAPER_SESSION_ID"),
		Actor:   os.Getenv("AGENT_REAPER_ACTOR_ID"),
		Project: os.Getenv("AGENT_REAPER_PROJECT_ID"),
	}
	return t, ok && t.valid()
}

func NewFrame(s monitor.Sample, alerts []monitor.LossReport) Frame {
	f := Frame{At: s.Time.UTC()}
	if s.Boot != "" {
		f.Boot = digest(s.Boot)
	}
	readings := monitor.LossReadings(s)
	var reserved map[uint64]bool
	if len(readings) > maxVolumes {
		f.gap("volumes_capped")
		if len(alerts) > maxVolumes {
			alerts = alerts[:maxVolumes]
			f.gap("alerts_capped")
		}
		// Reserve a reading for each retained crossing. Fill the other
		// slots in target order, without changing G's alert list.
		reserved = make(map[uint64]bool, len(alerts))
		for _, a := range alerts {
			reserved[a.Device] = true
		}
	}
	spare := maxVolumes - len(reserved)
	for _, v := range readings {
		if !reserved[v.Device] {
			if spare == 0 {
				continue
			}
			spare--
		}
		available := uint64(v.Available.Num)
		if v.ExactAvailable != 0 {
			available = uint64(v.ExactAvailable)
		}
		key := struct {
			Key    string
			Device uint64
			Total  float64
			Exact  uint64
		}{v.Key, v.Device, v.Total.Num, uint64(v.ExactTotal)}
		f.Volumes = append(f.Volumes, Volume{v.Device, digest(key), available})
	}
	if len(f.Volumes) == 0 {
		f.gap("volume_gap")
	}
	for _, a := range alerts {
		f.Alerts = append(f.Alerts, Crossing{a.ID, a.Device, a.Start, a.Lost})
	}
	return f
}
