package monitor

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Recorder appends watch samples to history under the state lock (research
// R9; spec FR-030). Only watch uses it.
type Recorder struct {
	Dir       *state.Dir
	Params    alert.Params
	Interval  time.Duration
	Retention time.Duration
	Cap       int64
	// Window is how far back LoadHistory reads to find the latest state.
	Window time.Duration
}

// RecordResult reports one recording attempt.
type RecordResult struct {
	Recorded bool
	Reason   string // why not recorded
	State    alert.State
	Events   []alert.Event
	Prune    history.PruneResult
}

// Record takes the state lock without waiting, re-reads the latest recorded
// alert state under it, evaluates obs, appends the record, prunes and
// releases. A busy lock or a failed history check records nothing and
// changes no state.
func (r *Recorder) Record(s Sample, obs []alert.Observation) RecordResult {
	lock, err := r.Dir.Lock()
	if err != nil {
		if errors.Is(err, state.ErrBusy) {
			return RecordResult{Reason: "state lock busy (another agent-reaper command is recording or applying)"}
		}
		return RecordResult{Reason: err.Error()}
	}
	defer lock.Release()
	st, err := history.OpenForWrite(r.Dir.Path)
	if err != nil {
		return RecordResult{Reason: err.Error()}
	}
	defer st.Close()
	view := LoadHistory(st, s.Time.Add(-r.Window), s.Time)
	if len(view.Refused) > 0 {
		return RecordResult{Reason: "history segment failed its checks: " + view.Refused[0]}
	}
	next, events := alert.Evaluate(r.Params, view.LatestState(), obs, alert.Clock{Now: s.Time, Boot: s.Boot, Interval: r.Interval})
	rec := Record{V: RecordVersion, Type: "sample", Interval: r.Interval.Seconds(), Boot: s.Boot, Sample: s, Events: events, State: next}
	if rec.Events == nil {
		rec.Events = []alert.Event{}
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return RecordResult{Reason: "cannot encode record: " + err.Error()}
	}
	if err := st.Append(history.SeriesSample, s.Time, line); err != nil {
		return RecordResult{Reason: err.Error()}
	}
	pr, err := st.Prune(s.Time, r.Retention, r.Cap)
	res := RecordResult{Recorded: true, State: next, Events: events, Prune: pr}
	if err != nil {
		res.Reason = "recorded; pruning failed: " + err.Error()
	}
	return res
}
