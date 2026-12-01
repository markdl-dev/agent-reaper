package monitor

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
)

// RecordVersion is the history record schema version (data-model.md).
const RecordVersion = 1

// Record is one sample-series history line (data-model.md "History record").
type Record struct {
	V        int           `json:"v"`
	Type     string        `json:"type"`
	Interval float64       `json:"interval"` // watch interval, seconds
	Boot     string        `json:"boot"`
	Sample   Sample        `json:"sample"`
	Events   []alert.Event `json:"events"`
	State    alert.State   `json:"state"`
}

// HistoryView is what a reader learned from recorded history.
type HistoryView struct {
	Available  bool
	Reason     string
	Samples    []Sample // recorded samples in the read window, oldest first
	Latest     *Record  // the newest valid record, if any
	Records    int
	Skipped    int // unparsable, wrong-version, future-dated or boot-inconsistent records
	Damaged    int
	InProgress bool
	Refused    []string
	Events     []alert.Event // recorded events in the window, oldest first
}

// LoadHistory reads sample records since the given time (plus the newest
// segment) from an opened store. Records dated after now are skipped and
// counted (FR-027).
func LoadHistory(st *history.Store, since, now time.Time) HistoryView {
	v := loadHistory(st, since, since, now)
	if v.Available && v.Latest == nil {
		// No valid record in the read window (for example a crash just after
		// the UTC day boundary left only a partial line): scan back at most one
		// more day for still-usable state (decision-20). Whether that state is
		// stale is decided by alert.IsStale, as for any other record.
		if w := loadHistory(st, since.Add(-24*time.Hour), since, now); w.Available && w.Latest != nil {
			return w
		}
	}
	return v
}

// loadHistory reads sample records from segments on or after readFrom's day
// (plus the newest segment); samples on or after since feed derivation.
func loadHistory(st *history.Store, readFrom, since, now time.Time) HistoryView {
	v := HistoryView{Available: true}
	lines, err := st.Read(history.SeriesSample, readFrom)
	if err != nil {
		return HistoryView{Reason: err.Error()}
	}
	v.Damaged, v.InProgress, v.Refused = lines.Damaged, lines.InProgress, lines.Refused
	if len(lines.Refused) > 0 {
		// A segment failed its safety checks: history is not trusted (FR-028).
		return HistoryView{Reason: "history segment failed its checks: " + lines.Refused[0], Refused: lines.Refused}
	}
	var recs []Record
	for _, ln := range lines.Lines {
		var r Record
		if err := json.Unmarshal(ln, &r); err != nil || !validRecord(r) || r.Sample.Time.After(now) {
			v.Skipped++
			continue
		}
		recs = append(recs, r)
	}
	// Boot consistency (FR-027): in time order, a boot identity that was
	// already left behind cannot reappear (A, B, A); such records are skipped.
	sort.SliceStable(recs, func(i, j int) bool { return recs[i].Sample.Time.Before(recs[j].Sample.Time) })
	left := map[string]bool{}
	current := ""
	for _, r := range recs {
		if r.Boot != current {
			if left[r.Boot] {
				v.Skipped++
				continue
			}
			if current != "" {
				left[current] = true
			}
			current = r.Boot
		}
		v.Records++
		if !r.Sample.Time.Before(since) {
			v.Samples = append(v.Samples, r.Sample)
			v.Events = append(v.Events, r.Events...)
		}
		if v.Latest == nil || !r.Sample.Time.Before(v.Latest.Sample.Time) {
			rc := r
			v.Latest = &rc
		}
	}
	// The latest record is always usable for same-boot comparisons (swap-out
	// growth) even when recording paused longer than the read window.
	if v.Latest != nil && v.Latest.Sample.Time.Before(since) {
		v.Samples = append([]Sample{v.Latest.Sample}, v.Samples...)
	}
	return v
}

// maxClearSamples is the policy bound on clear_samples; a persisted recovery
// streak is always below it.
const maxClearSamples = 10

// validRecord checks the invariants of a recorded sample before it is
// trusted (FR-027): version and type, consistent boot and time in sample and
// state, a platform, a finite non-negative interval, a state map and valid
// value availabilities.
func validRecord(r Record) bool {
	if r.V != RecordVersion || r.Type != "sample" || r.Sample.Time.IsZero() || r.Sample.Platform == "" || r.Boot == "" ||
		r.Boot != r.Sample.Boot || r.State.Boot != r.Boot || !r.State.Time.Equal(r.Sample.Time) ||
		r.State.Subjects == nil || r.Interval < 0 || math.IsNaN(r.Interval) || math.IsInf(r.Interval, 0) ||
		math.Abs(r.State.Interval.Seconds()-r.Interval) > 1e-6 || r.Interval < 10 || r.Interval > 3600 {
		return false
	}
	for _, e := range r.Events {
		if e.Time.After(r.Sample.Time) {
			return false
		}
	}
	for _, st := range r.State.Subjects {
		if st.Recovery < 0 || st.Recovery >= maxClearSamples {
			return false // a legitimate streak never reaches the clear_samples bound
		}
		for _, ts := range []time.Time{st.Since, st.ReportedAt, st.UnreadableAt, st.ReadableAt} {
			if ts.After(r.Sample.Time) {
				return false // a future timestamp would suppress events indefinitely
			}
		}
	}
	for _, m := range r.Sample.Metrics() {
		switch m.Value.Avail {
		case Avail:
			// Type check: the pressure level is categorical, every other host
			// metric numeric (a damaged string would otherwise decode as 0).
			if m.Name == "memory.pressure" {
				if m.Value.Text != "normal" && m.Value.Text != "warning" && m.Value.Text != "critical" {
					return false
				}
			} else if m.Value.Text != "" {
				return false
			}
		case Unavailable, InsufficientHx, NotApplicable:
		default:
			return false
		}
	}
	return true
}

// OpenHistory opens history read-only for display; an absent directory is
// reported as unavailable, not as an error.
func OpenHistory(stateDir string, since, now time.Time) HistoryView {
	st, err := history.Open(stateDir)
	if errors.Is(err, history.ErrAbsent) {
		return HistoryView{Reason: "no history recorded yet (history comes from `agent-reaper watch`)"}
	}
	if err != nil {
		return HistoryView{Reason: err.Error()}
	}
	defer st.Close()
	// Every series (samples and growth) passes its checks, or history is
	// unavailable for display too (FR-028).
	if bad, err := st.Verify(); err != nil {
		return HistoryView{Reason: err.Error()}
	} else if len(bad) > 0 {
		return HistoryView{Reason: "history segment failed its checks: " + bad[0], Refused: bad}
	}
	return LoadHistory(st, since, now)
}

// LatestState returns the latest recorded alert state, or an empty state.
func (v HistoryView) LatestState() alert.State {
	if v.Latest == nil {
		return alert.State{}
	}
	s := v.Latest.State
	if s.Subjects == nil {
		s.Subjects = map[string]alert.SubjectState{}
	}
	return s
}
