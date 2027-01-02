package timeline

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

type Allocation struct {
	Slot      int    `json:"slot"`
	Kind      string `json:"kind"`
	Baseline  int64  `json:"baseline_bytes"`
	Peak      int64  `json:"observed_peak_bytes"`
	End       int64  `json:"end_bytes"`
	Temporary int64  `json:"temporary_bytes"`
	Retained  int64  `json:"retained_bytes"`
}
type Reading struct {
	At             *time.Time   `json:"at"`
	AvailableDelta *int64       `json:"available_delta_bytes"`
	Partial        bool         `json:"partial"`
	Scopes         []Allocation `json:"scopes,omitempty"`
}

// A reference identifies an observed change within the loss window.
// It carries no causal weight, even if a task had a writable handle.
type Reference struct {
	At             time.Time `json:"at"`
	File           string    `json:"file"`
	Task           string    `json:"task,omitempty"`
	ProcessToFile  string    `json:"process_to_file"`
	FileToIncident string    `json:"file_to_incident"`
}

type Incident struct {
	Evidence []Reference `json:"evidence,omitempty"`
	Capped   bool        `json:"evidence_capped,omitempty"`
	Crossing
	At      time.Time `json:"at"`
	Initial Reading   `json:"crossing"`
	Five    Reading   `json:"after_5m"`
	Fifteen Reading   `json:"after_15m"`
}
type Report struct {
	Confidence map[string]string `json:"confidence"`
	Frames     []Frame           `json:"frames"`
	Incidents  []Incident        `json:"incidents"`
	Truncated  bool              `json:"truncated"`
}

func ValidID(id string) bool { return opaque.MatchString(id) }

func volume(f Frame, dev uint64) Volume {
	for _, v := range f.Volumes {
		if v.Device == dev {
			return v
		}
	}
	return Volume{}
}

func scope(f Frame, base Scope) *Scope {
	for i := range f.Scopes {
		s := &f.Scopes[i]
		if s.Slot == base.Slot && s.Device == base.Device && s.ID == base.ID && s.Kind == base.Kind {
			if s.Bytes == nil || s.Root != "" && base.Root != "" && s.Root != base.Root {
				return nil
			}
			return s
		}
	}
	return nil
}

const maxHostGap = 2 * time.Minute

// Intermediate file observations cannot fill gaps in host coverage.
func hasHostGap(rows []Frame) bool {
	prev := rows[0].At
	for _, f := range rows {
		if f.FilesOnly {
			continue
		}
		if f.At.Sub(prev) > maxHostGap {
			return true
		}
		prev = f.At
	}
	return false
}

// Follow the first comparable host sample at or after the requested
// horizon. A missing endpoint or intervening boot/volume break is unknown.
func measure(rows []Frame, start, cross int, a Crossing, delay time.Duration) Reading {
	unknown := Reading{Partial: true}
	at := rows[cross].At
	v := volume(rows[cross], a.Device)
	if rows[cross].FilesOnly || v.ID == "" {
		return unknown
	}
	end := cross
	target := at.Add(delay)
	prev := at
	for ; end < len(rows); end++ {
		f := rows[end]
		if f.Boot != rows[cross].Boot {
			return unknown
		}
		if f.FilesOnly {
			continue
		}
		if f.At.Sub(prev) > maxHostGap || volume(f, a.Device).ID != v.ID {
			return unknown
		}
		prev = f.At
		if !f.At.Before(target) {
			break
		}
	}
	if end == len(rows) || prev.Sub(target) > time.Minute {
		return unknown
	}
	n := volume(rows[end], a.Device).Available
	if max(v.Available, n)-min(v.Available, n) > 1<<63-1 {
		return unknown
	}
	delta := int64(n) - int64(v.Available)
	r := Reading{At: &prev, AvailableDelta: &delta}
	if start == len(rows) || rows[start].FilesOnly || !rows[start].At.Equal(a.Start) || rows[start].Boot != rows[cross].Boot || volume(rows[start], a.Device).ID != v.ID {
		r.Partial = true
		return r
	}
	// A gap before the crossing affects allocation coverage but leaves
	// comparable available-space measurements since the crossing usable.
	r.Partial = hasHostGap(rows[start : cross+1])
	// Slots are unique within a frame. Equal counts and a match for
	// every slot catch additions and removals, even for aliases.
	base := rows[start]
	for i, f := range rows[start : end+1] {
		if slices.Contains(f.Gaps, "partial") || slices.Contains(f.Gaps, "sample_gap") ||
			i > 0 && slices.Contains(f.Gaps, "baseline") ||
			len(f.Scopes) != len(base.Scopes) ||
			slices.ContainsFunc(f.Scopes, func(s Scope) bool { return s.Gap != "" || scope(base, s) == nil }) {
			r.Partial = true
			break
		}
	}
	seen := map[string]bool{}
	for _, s := range base.Scopes {
		if s.Device != a.Device || s.Bytes == nil {
			continue
		}
		last := scope(rows[end], s)
		if last == nil {
			r.Partial = true
			continue
		}
		// Pair on the mount-sensitive ID before counting physical roots.
		// Older frames may only have the slot identity.
		root := cmp.Or(s.Root, last.Root, s.ID)
		if seen[root] {
			continue
		}
		seen[root] = true
		peak := *s.Bytes
		for _, f := range rows[start : end+1] {
			if f.Boot != rows[cross].Boot || !f.FilesOnly && volume(f, a.Device).ID != v.ID {
				r.Partial = true
				continue
			}
			if x := scope(f, s); x != nil {
				peak = max(peak, *x.Bytes)
			} else {
				r.Partial = true
			}
		}
		retained := max(0, *last.Bytes-*s.Bytes)
		r.Scopes = append(r.Scopes, Allocation{s.Slot, s.Kind, *s.Bytes, peak, *last.Bytes, peak - *s.Bytes - retained, retained})
	}
	if len(r.Scopes) == 0 {
		r.Partial = true
	}
	return r
}

func (inc *Incident) link(rows []Frame, cross Frame) {
	v := volume(cross, inc.Device)
	if v.ID == "" || cross.FilesOnly || len(rows) == 0 || rows[0].FilesOnly || !rows[0].At.Equal(inc.Start) || hasHostGap(rows) {
		return
	}
	for _, f := range rows {
		if f.Boot != cross.Boot || !f.FilesOnly && volume(f, inc.Device).ID != v.ID {
			inc.Evidence = nil
			return
		}
		if !f.At.After(inc.Start) {
			continue
		}
		if slices.Contains(f.Gaps, "changes_capped") {
			inc.Capped = true
		}
		for _, c := range f.Changes {
			if c.Device != inc.Device {
				continue
			}
			if len(inc.Evidence) >= 64 {
				inc.Capped = true
				break
			}
			ref := Reference{At: c.ObservedAt, File: c.File, ProcessToFile: "unknown", FileToIncident: "same_volume_window_only"}
			if c.Link > 0 && c.Link <= len(f.Tasks) {
				ref.Task = f.Tasks[c.Link-1].Task.Task
				ref.ProcessToFile = "writable_access_only"
			}
			inc.Evidence = append(inc.Evidence, ref)
		}
	}
}

func Query(rows []Frame, id string) (Report, error) {
	r := Report{Confidence: map[string]string{
		"trigger_to_task":   "declared identifiers, unauthenticated",
		"task_to_process":   "declared PID and start, live lineage checked",
		"process_to_file":   "writable_descriptor means access only, writer unproven",
		"file_to_scope":     "observed allocation change by device and inode",
		"scope_to_incident": "same device and time window only, no causal credit",
		"recovery":          "observed available space change, no cause or closure",
	}, Incidents: []Incident{}}
	ids := make(map[string]bool)
	copied := false
	for i, f := range rows {
		if !f.validWith(rows[:i], ids) || i > 0 && !f.At.After(rows[i-1].At) {
			return Report{}, errStore
		}
		// Older frames can name a task despite an incomplete scan of a
		// competing declaration. Suppress the link in both query views.
		if f.unverifiedLinks() {
			if !copied {
				rows = slices.Clone(rows)
				copied = true
			}
			rows[i].Changes = slices.Clone(f.Changes)
			for j := range rows[i].Changes {
				c := &rows[i].Changes[j]
				c.Link, c.Writer = 0, "unknown"
			}
		}
	}
incidents:
	for i := len(rows) - 1; i >= 0; i-- {
		f := rows[i]
		for _, a := range f.Alerts {
			if id == "" && len(r.Incidents) == 16 {
				r.Truncated = true
				break incidents
			}
			if id != "" && a.ID != id {
				continue
			}
			start, _ := a.startIndex(rows[:i])
			inc := Incident{Crossing: a, At: f.At}
			inc.link(rows[start:i+1], f)
			inc.Initial = measure(rows, start, i, a, 0)
			inc.Five = measure(rows, start, i, a, 5*time.Minute)
			inc.Fifteen = measure(rows, start, i, a, 15*time.Minute)
			r.Incidents = append(r.Incidents, inc)
			if id != "" {
				end := i + 1
				for end < len(rows) && rows[end].At.Sub(f.At) <= 16*time.Minute {
					end++
				}
				r.Frames = rows[start:end]
			}
		}
	}
	if id != "" && len(r.Incidents) == 0 {
		return Report{}, errStore
	}
	if id == "" {
		r.Truncated = r.Truncated || len(rows) > 100
		r.Frames = rows[max(0, len(rows)-100):]
	}
	return r, nil
}

func (r Report) Text(w io.Writer) error {
	var b strings.Builder
	for _, k := range []string{"trigger_to_task", "task_to_process", "process_to_file", "file_to_scope", "scope_to_incident", "recovery"} {
		fmt.Fprintf(&b, "%s  %s\n", k, r.Confidence[k])
	}
	if r.Truncated {
		b.WriteString("Showing up to 100 recent frames and 16 incidents. Select an incident for its window.\n")
	}
	for _, a := range r.Incidents {
		fmt.Fprintf(&b, "incident %s device %d lost %d bytes %s to %s\n", a.ID, a.Device, a.Lost, a.Start.Format(time.RFC3339Nano), a.At.Format(time.RFC3339Nano))
		for _, ref := range a.Evidence {
			fmt.Fprintf(&b, "  %s file %s task %s %s %s\n", ref.At.Format(time.RFC3339Nano), ref.File, ref.Task, ref.ProcessToFile, ref.FileToIncident)
		}
		if a.Capped {
			b.WriteString("  evidence capped\n")
		}
		for i, x := range []Reading{a.Initial, a.Five, a.Fifteen} {
			fmt.Fprintf(&b, "  %s ", []string{"crossing", "+5m", "+15m"}[i])
			if x.AvailableDelta == nil {
				b.WriteString("unknown\n")
				continue
			}
			fmt.Fprintf(&b, "%s available %+d bytes partial=%t\n", x.At.Format(time.RFC3339Nano), *x.AvailableDelta, x.Partial)
			for _, s := range x.Scopes {
				fmt.Fprintf(&b, "    scope %d %s baseline %d observed peak %d end %d temporary %d retained %d bytes\n", s.Slot, s.Kind, s.Baseline, s.Peak, s.End, s.Temporary, s.Retained)
			}
		}
	}
	for _, f := range r.Frames {
		fmt.Fprintf(&b, "%s boot %s gaps %v\n", f.At.Format(time.RFC3339Nano), f.Boot, f.Gaps)
		for _, v := range f.Volumes {
			fmt.Fprintf(&b, "  device %d available %d bytes\n", v.Device, v.Available)
		}
		for _, s := range f.Scopes {
			fmt.Fprintf(&b, "  scope %d %s ", s.Slot, s.Kind)
			if s.Bytes == nil {
				fmt.Fprintln(&b, s.Gap)
			} else {
				fmt.Fprintf(&b, "device %d allocated %d bytes %s\n", s.Device, *s.Bytes, s.Gap)
			}
		}
		for i, t := range f.Tasks {
			fmt.Fprintf(&b, "  link %d descriptor %s trigger %s task %s session %s actor %s project %s lineage (pid start_us) %v\n", i+1, t.DescriptorAt.Format(time.RFC3339Nano), t.Trigger, t.Task.Task, t.Session, t.Actor, t.Project, t.Lineage)
		}
		for _, c := range f.Changes {
			fmt.Fprintf(&b, "  %s scope %d file %s %d -> %d (%+d bytes) %s link %d\n", c.ObservedAt.Format(time.RFC3339Nano), c.Slot, c.File, c.Before, c.After, c.Delta, c.Writer, c.Link)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
