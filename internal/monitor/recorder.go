package monitor

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

var farFuture = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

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
	// VisibleLoss contains only claims verified after an append error.
	// The sample is still reported as not recorded.
	VisibleLoss []LossReport
	Recorded    bool
	Reason      string // why not recorded
	State       alert.State
	Events      []alert.Event
	Prune       history.PruneResult
	// GrowthRecorded is how many of the given growth records were appended
	// (all of them, or none when the sample was not recorded).
	GrowthRecorded int
	// View is the evaluation computed under the lock from the re-read
	// history (set when recorded).
	View *View
}

// Evaluator derives observations for a sample from history read under the
// lock (so history-dependent values such as swap-out growth and fill rate
// are never computed from a stale read).
type Evaluator func(s Sample, hv HistoryView) View

// Record takes the state lock without waiting, re-reads the latest recorded
// alert state under it, evaluates obs, appends the record, prunes and
// releases. A busy lock or a failed history check records nothing and
// changes no state.
func (r *Recorder) Record(s Sample, eval Evaluator) RecordResult {
	return r.RecordWithGrowth(s, nil, eval)
}

// RecordWithGrowth records s and the completed growth measurements in one
// step under the lock (FR-032): the growth lines are appended first, then the
// sample. Nothing is appended unless every record is valid.
func (r *Recorder) RecordWithGrowth(s Sample, growth []GrowthRecord, eval Evaluator) RecordResult {
	return r.recordWithGrowth(s, growth, eval, (*history.Store).Append)
}

func (r *Recorder) recordWithGrowth(s Sample, growth []GrowthRecord, eval Evaluator, appendSample func(*history.Store, byte, time.Time, []byte) error) RecordResult {
	if s.Boot == "" {
		// Without a boot identity, state could be carried across a reboot;
		// such samples are shown but never recorded.
		return RecordResult{Reason: "boot identity unavailable"}
	}
	// The evaluator also indexes observations by target key. Reject
	// collisions before it sees either reading or we open history.
	if !validFilesystemKeys(s.Filesystems) {
		return RecordResult{Reason: "invalid or duplicate filesystem key; not recorded"}
	}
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
	if bad, err := st.Verify(); err != nil {
		return RecordResult{Reason: err.Error()}
	} else if len(bad) > 0 {
		return RecordResult{Reason: "history segment failed its checks: " + bad[0]}
	}
	// Read with an unbounded "now" so every later record (even after a large
	// backwards clock jump) is seen when deciding whether s is the newest.
	view := LoadHistory(st, s.Time.Add(-r.Window), farFuture)
	if reason, ok := recordable(view); !ok {
		return RecordResult{Reason: reason}
	}
	if view.Latest != nil && !view.Latest.Sample.Time.Before(s.Time) {
		// Another watch recorded a newer (or simultaneous) sample first; an
		// older sample would regress state and history order.
		return RecordResult{Reason: "a newer sample is already recorded (another watch is running, or the clock moved back)"}
	}
	// Keep older samples out of pressure derivation and the growth read.
	lossHistory := view.Samples
	if r.Window < lossHistoryWindow {
		since := s.Time.Add(-lossHistoryWindow)
		extended := loadHistory(st, since, since, farFuture)
		if reason, ok := recordable(extended); !ok {
			return RecordResult{Reason: reason}
		}
		lossHistory = extended.Samples
	}
	var glines [][]byte
	for _, g := range growth {
		// The measurement may have started after this sample's collection;
		// only a date after the recording time is invalid.
		if !validGrowth(g, time.Now().UTC()) {
			return RecordResult{Reason: "growth measurement failed history validation; not recorded"}
		}
		b, err := json.Marshal(g)
		if err != nil {
			return RecordResult{Reason: "cannot encode growth record: " + err.Error()}
		}
		glines = append(glines, b)
	}
	view.Growth = append(view.Growth, growth...)
	v := eval(s, view)
	next, events := alert.Evaluate(r.Params, view.LatestState(), v.Observations, alert.Clock{Now: s.Time, Boot: s.Boot, Interval: r.Interval})
	// History keeps only the recorded agent projection (FR-024).
	rs := s
	// G rejects additional kinds in v1. Keep the policy classification
	// in the live sample and timeline. Distinct stamps prevent estimates
	// across a change of classification, including rollback to directory.
	rs.LossScopes = slices.Clone(s.LossScopes)
	for i, x := range rs.LossScopes {
		if x.Kind == "temp" || x.Kind == "worktree" {
			rs.LossScopes[i].Kind = "directory"
			if x.Bytes != nil && defRe.MatchString(x.Stamp) {
				rs.LossScopes[i].Stamp = GrowthDef(x.Stamp, x.Kind)
			}
		}
	}
	if s.Agents != nil {
		p := s.Agents.Recorded()
		rs.Agents = &p
	}
	if s.Probe != nil {
		p := s.Probe.Recorded()
		rs.Probe = &p
	}
	v.LossGaps = lossGaps(s, lossHistory, r.Params)
	v.LossAlerts = rapidLoss(rs, lossHistory, r.Params)
	rec := Record{
		LossMaxGap: &r.Params.MaxGap,
		LossScopes: rs.LossScopes,
		V:          RecordVersion, Type: "sample", Interval: r.Interval.Seconds(),
		Boot: s.Boot, Sample: rs, Events: events, State: next,
	}
	for i := range v.LossAlerts {
		a := &v.LossAlerts[i]
		for j, x := range a.Changes {
			a.Changes[j].Kind = s.LossScopes[x.Scope-1].Kind
		}
		var id [16]byte
		rand.Read(id[:])
		a.ID = hex.EncodeToString(id[:])
		rec.LossClaims = append(rec.LossClaims, LossClaim{Device: a.Device, ID: a.ID})
	}
	if rec.Events == nil {
		rec.Events = []alert.Event{}
	}
	// Never append a record the readers would reject: that would stop all
	// later recording (collection and history validation must agree).
	if !validRecord(rec) {
		return RecordResult{Reason: "sample failed history validation; not recorded"}
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return RecordResult{Reason: "cannot encode record: " + err.Error()}
	}
	// Refuse a line the store would reject before writing anything, so growth
	// is never recorded without its sample (and stays pending for the next).
	for _, l := range append([][]byte{line}, glines...) {
		if len(l)+1 > history.MaxLine {
			return RecordResult{Reason: fmt.Sprintf("record of %d bytes exceeds the %d-byte history line limit; not recorded", len(l), history.MaxLine)}
		}
	}
	if len(glines) > 0 {
		// One batch with one flush per segment, so a pattern matching
		// thousands of subdirectories does not hold the lock for thousands
		// of flushes. The segment is the latest record's day: a later-dated
		// segment only delays retention, never shortens it.
		last := growth[0].Time
		for _, g := range growth {
			if g.Time.After(last) {
				last = g.Time
			}
		}
		if n, err := st.AppendBatch(history.SeriesGrowth, last, glines); err != nil {
			return RecordResult{Reason: "growth not recorded: " + err.Error(), GrowthRecorded: n}
		}
	}
	if err := appendSample(st, history.SeriesSample, s.Time, line); err != nil {
		res := RecordResult{Reason: err.Error(), GrowthRecorded: len(glines)}
		if len(rec.LossClaims) != 0 && r.visibleClaim(s.Time, line) {
			res.VisibleLoss = v.LossAlerts
		}
		return res
	}
	pr, err := st.Prune(s.Time, r.Retention, r.Cap)
	v.State, v.Transitions, v.Overall = next, events, alert.Overall(next)
	// Report history as it is after this append and prune.
	v.History = LoadHistory(st, s.Time.Add(-r.Window), farFuture)
	res := RecordResult{Recorded: true, State: next, Events: events, Prune: pr, View: &v, GrowthRecorded: len(glines)}
	if err != nil {
		res.Reason = "recorded; pruning failed: " + err.Error()
	}
	return res
}

// A flush can fail after a complete append. Reopen read-only while we
// still own the lock, since the failed handle may no longer be usable.
// Require the exact validated line, including this attempt's random IDs.
func (r *Recorder) visibleClaim(at time.Time, line []byte) bool {
	st, err := history.Open(r.Dir.Path)
	if err != nil {
		return false
	}
	defer st.Close()
	since := sampleReadFrom(at, r.Window)
	lines, err := st.Read(history.SeriesSample, since)
	if err != nil || lines.InProgress || len(lines.Lines) == 0 || !bytes.Equal(lines.Lines[len(lines.Lines)-1], line) {
		return false
	}
	view := decodeSamples(lines, since, farFuture)
	_, ok := recordable(view)
	return ok && view.Latest != nil && view.Latest.Sample.Time.Equal(at) && !tiedLossTime(view.Samples, len(view.Samples)-1)
}

// recordable reports whether a history view read under the lock is safe to
// append after: no refused segment, and the read itself succeeded (an I/O
// error would otherwise look like empty history and reset alert continuity).
func recordable(view HistoryView) (string, bool) {
	if len(view.Refused) > 0 {
		return "history segment failed its checks: " + view.Refused[0], false
	}
	if !view.Available {
		return "history unavailable: " + view.Reason, false
	}
	// Damaged or invalid records are ambiguous state: recording stops rather
	// than appending over (and later pruning) them (constitution v1.2.0
	// Principle I). An unterminated final line of the newest segment is the
	// crash remnant the append path handles by starting a new segment, so it is
	// not treated as damage.
	if n := view.Damaged + view.Skipped; n > 0 {
		return fmt.Sprintf("history contains %d damaged or invalid record(s); recording stopped until the damaged segment is inspected or removed", n), false
	}
	return "", true
}
