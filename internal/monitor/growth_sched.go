package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// SubjGrowthPrefix starts growth subject keys: growth:<label>[/<subdir>].
const SubjGrowthPrefix = "growth:"

// GrowthSubject names the subject of a target or one of its subdirectories.
func GrowthSubject(label, subdir string) string {
	if subdir == "" {
		return SubjGrowthPrefix + label
	}
	return SubjGrowthPrefix + label + "/" + subdir
}

// GrowthTarget is a configured growth target as monitoring uses it: the
// display label (redacted and sanitized), the raw path, which is never
// recorded, and Def, a hash of path and pattern (data-model.md Growth
// record.def).
type GrowthTarget struct {
	Label     string
	Path      string
	Pattern   string
	AlertSize int64
	Def       string
}

// Key identifies a target definition across measurements.
func (t GrowthTarget) Key() string { return t.Label + "\x00" + t.Def }

// GrowthDef hashes a target's path and pattern, so a redefined target starts
// a fresh baseline.
func GrowthDef(path, pattern string) string {
	h := sha256.Sum256([]byte(path + "\x00" + pattern))
	return hex.EncodeToString(h[:8])
}

// labelRedactor only masks secret-shaped text and control characters (no
// home-path shortening applies to labels or directory names).
var labelRedactor = redact.New("")

// GrowthTargets returns the configured targets (FR-031). A label changed by
// redaction gets the first 8 characters of its definition hash, so distinct
// labels that redact alike stay distinct subjects without revealing the
// label; a remaining clash (the same path and pattern) gets #2, #3 in policy
// order.
func GrowthTargets(p *policy.Policy) []GrowthTarget {
	var out []GrowthTarget
	used := map[string]bool{}
	for _, g := range p.Monitor.Growth {
		def := GrowthDef(g.Path, g.Pattern)
		label := labelRedactor.String(g.Label)
		if label != g.Label {
			label += "#" + def[:8]
		}
		for n, orig := 2, label; used[label]; n++ {
			label = fmt.Sprintf("%s#%d", orig, n)
		}
		used[label] = true
		out = append(out, GrowthTarget{Label: label, Path: g.Path, Pattern: g.Pattern, AlertSize: g.AlertSize, Def: def})
	}
	return out
}

// GrowthRecord is one growth-series history line (data-model.md Growth
// record.v, .type, .time, .label, .subdir, .def, .size, .status and
// .duration). It holds no path.
type GrowthRecord struct {
	V        int       `json:"v"`
	Type     string    `json:"type"`
	Time     time.Time `json:"time"`
	Label    string    `json:"label"`
	Subdir   string    `json:"subdir,omitempty"`
	Def      string    `json:"def"`
	Size     *int64    `json:"size,omitempty"`
	Status   string    `json:"status,omitempty"`
	Duration float64   `json:"duration"` // seconds
}

var defRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// validGrowth checks a growth record before it is trusted: version, type, a
// time not after now, a label, a definition hash, exactly one of a
// non-negative size or a known status, and a finite non-negative duration.
func validGrowth(r GrowthRecord, now time.Time) bool {
	if r.V != RecordVersion || r.Type != "growth" || r.Time.IsZero() || r.Time.After(now) || r.Label == "" ||
		!defRe.MatchString(r.Def) || math.IsNaN(r.Duration) || math.IsInf(r.Duration, 0) || r.Duration < 0 {
		return false
	}
	switch r.Status {
	case "":
		return r.Size != nil && *r.Size >= 0
	case GrowthAbsent, GrowthDenied, GrowthTimeout, GrowthError:
		return r.Size == nil && r.Subdir == ""
	}
	return false
}

// growthRecords turns one measurement into records: the target total, then
// each matched subdirectory (redacted and sanitized names, FR-044), or one
// record with the failure status. Subdirectories whose names sanitize alike
// are one record with their summed size, so a subdirectory's identity never
// depends on which others exist.
func growthRecords(t GrowthTarget, start time.Time, dur time.Duration, res GrowthResult) []GrowthRecord {
	base := GrowthRecord{V: RecordVersion, Type: "growth", Time: start.UTC(), Label: t.Label, Def: t.Def, Duration: dur.Seconds()}
	if res.Status != "" {
		base.Status = res.Status
		return []GrowthRecord{base}
	}
	total := base
	total.Size = &res.Size
	out := []GrowthRecord{total}
	sums := map[string]int64{}
	var names []string
	for _, s := range res.Subdirs {
		name := labelRedactor.String(s.Name)
		if _, ok := sums[name]; !ok {
			names = append(names, name)
		}
		sums[name] += s.Size
	}
	sort.Strings(names)
	for _, name := range names {
		r := base
		r.Subdir = name
		size := sums[name]
		r.Size = &size
		out = append(out, r)
	}
	return out
}

// LastMeasured returns the time of each target definition's latest
// measurement (any status) from recorded growth history.
func LastMeasured(recs []GrowthRecord) map[string]time.Time {
	out := map[string]time.Time{}
	for _, r := range recs {
		if r.Subdir != "" {
			continue
		}
		k := GrowthTarget{Label: r.Label, Def: r.Def}.Key()
		if r.Time.After(out[k]) {
			out[k] = r.Time
		}
	}
	return out
}

// GrowthRunner measures due targets in watch, one at a time, oldest
// measurement first, in its own goroutine so that sampling is never delayed
// (FR-032, FR-038). Completed measurements wait in pending until the next
// recorded sample takes them.
type GrowthRunner struct {
	Targets  []GrowthTarget
	Interval time.Duration // growth_interval
	Timeout  time.Duration // growth_timeout, per target
	Measure  func(ctx context.Context, root, pattern string) GrowthResult
	Now      func() time.Time

	mu      sync.Mutex
	pending []GrowthRecord
}

// due returns the targets due at now, never-measured first and then oldest
// measurement first, and otherwise how long until the next one is due.
func (g *GrowthRunner) due(now time.Time, last map[string]time.Time) ([]GrowthTarget, time.Duration) {
	type cand struct {
		t     GrowthTarget
		last  time.Time
		index int
	}
	var due []cand
	wait := time.Duration(-1)
	for i, t := range g.Targets {
		l, ok := last[t.Key()]
		if !ok || now.Sub(l) >= g.Interval {
			due = append(due, cand{t, l, i})
			continue
		}
		if w := l.Add(g.Interval).Sub(now); wait < 0 || w < wait {
			wait = w
		}
	}
	sort.SliceStable(due, func(i, j int) bool { return due[i].last.Before(due[j].last) })
	out := make([]GrowthTarget, len(due))
	for i, c := range due {
		out[i] = c.t
	}
	if len(out) > 0 {
		wait = 0
	}
	return out, wait
}

// Start runs the measurement goroutine until ctx ends. last holds recorded
// measurement times. A measurement in progress when ctx ends is abandoned
// and never recorded. The returned channel closes when the goroutine exits.
func (g *GrowthRunner) Start(ctx context.Context, last map[string]time.Time) <-chan struct{} {
	done := make(chan struct{})
	measure, now := g.Measure, g.Now
	if measure == nil {
		measure = MeasureGrowth
	}
	if now == nil {
		now = time.Now
	}
	seen := map[string]time.Time{}
	for k, v := range last {
		seen[k] = v
	}
	// stuck holds walks abandoned at their time limit that have not returned
	// yet (blocked in the kernel, for example on an unresponsive network
	// filesystem). Such a target records timeout without a second walk until
	// the first returns, so at most one abandoned walk exists per target.
	stuck := map[string]chan struct{}{}
	go func() {
		defer close(done)
		for {
			order, wait := g.due(now(), seen)
			if len(order) == 0 {
				if wait < 0 {
					<-ctx.Done() // no targets
					return
				}
				t := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					t.Stop()
					return
				case <-t.C:
				}
				continue
			}
			t := order[0]
			start := now()
			res, elapsed := g.measureOne(ctx, measure, t, stuck)
			if ctx.Err() != nil {
				return // watch stopped: abandoned, not recorded
			}
			recs := growthRecords(t, start, elapsed, res)
			g.mu.Lock()
			g.pending = append(g.pending, recs...)
			g.mu.Unlock()
			seen[t.Key()] = start
		}
	}()
	return done
}

// measureOne measures t within the target's time limit. The walk runs in
// its own goroutine so that a call blocked in the kernel, which no context
// can interrupt, still ends the measurement at the limit as timeout (FR-032).
func (g *GrowthRunner) measureOne(ctx context.Context, measure func(context.Context, string, string) GrowthResult,
	t GrowthTarget, stuck map[string]chan struct{}) (GrowthResult, time.Duration) {
	key := t.Key()
	if fin, ok := stuck[key]; ok {
		select {
		case <-fin:
			delete(stuck, key)
		default:
			return GrowthResult{Status: GrowthTimeout}, 0
		}
	}
	mctx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	resc := make(chan GrowthResult, 1)
	fin := make(chan struct{})
	began := time.Now()
	go func() {
		defer close(fin)
		resc <- measure(mctx, t.Path, t.Pattern)
	}()
	select {
	case res := <-resc:
		if mctx.Err() == nil {
			return res, time.Since(began)
		}
		// Returned, but only after the limit: a timeout, never a size.
		return GrowthResult{Status: GrowthTimeout}, time.Since(began)
	case <-mctx.Done():
	}
	select {
	case <-resc: // returned after the limit: a timeout all the same
	default:
		stuck[key] = fin
	}
	return GrowthResult{Status: GrowthTimeout}, time.Since(began)
}

// Take returns and clears the completed measurements. It never waits for a
// measurement in progress.
func (g *GrowthRunner) Take() []GrowthRecord {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := g.pending
	g.pending = nil
	return out
}

// Requeue puts records that were not recorded back in front of pending, for
// the next recorded sample.
func (g *GrowthRunner) Requeue(recs []GrowthRecord) {
	if len(recs) == 0 {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending = append(append([]GrowthRecord(nil), recs...), g.pending...)
}

// Baseline ages (FR-032).
const (
	growthBaselinePreferred = 24 * time.Hour
	growthBaselineMinimum   = 3 * time.Hour
)

// GrowthBaseline returns the baseline for cur: the newest successful
// measurement of the same target, subdirectory and definition at least 24 h
// older, or failing that the oldest at least 3 h older (FR-032).
func GrowthBaseline(cur GrowthRecord, hist []GrowthRecord) (GrowthRecord, bool) {
	var newest24, oldest3 *GrowthRecord
	for i := range hist {
		h := &hist[i]
		if h.Label != cur.Label || h.Subdir != cur.Subdir || h.Def != cur.Def || h.Size == nil {
			continue
		}
		age := cur.Time.Sub(h.Time)
		if age >= growthBaselinePreferred && (newest24 == nil || h.Time.After(newest24.Time)) {
			newest24 = h
		}
		if age >= growthBaselineMinimum && (oldest3 == nil || h.Time.Before(oldest3.Time)) {
			oldest3 = h
		}
	}
	switch {
	case newest24 != nil:
		return *newest24, true
	case oldest3 != nil:
		return *oldest3, true
	}
	return GrowthRecord{}, false
}

// GrowthEntry is the latest measurement of a target or subdirectory with its
// growth over the baseline.
type GrowthEntry struct {
	Subdir      string    `json:"subdir,omitempty"`
	Size        Value     `json:"size"`
	Status      string    `json:"status,omitempty"`
	Measured    time.Time `json:"measured,omitzero"`
	Delta       Value     `json:"delta"`
	BaselineAge float64   `json:"baseline_age,omitempty"` // seconds
}

// GrowthTargetView is one target as status and watch show it.
type GrowthTargetView struct {
	Label     string        `json:"label"`
	AlertSize int64         `json:"alert_size"`
	Total     GrowthEntry   `json:"total"`
	Subdirs   []GrowthEntry `json:"subdirs,omitempty"`
	Growers   []GrowthEntry `json:"growers,omitempty"` // largest positive deltas, at most `growers`
}

// growthKey identifies one target or subdirectory series in growth history.
type growthKey struct{ label, def, subdir string }

func growthEntry(cur GrowthRecord, hist []GrowthRecord) GrowthEntry {
	e := GrowthEntry{Subdir: cur.Subdir, Measured: cur.Time, Status: cur.Status}
	if cur.Status != "" || cur.Size == nil {
		e.Size = Missing("measurement " + cur.Status)
		e.Delta = Missing("measurement " + cur.Status)
		return e
	}
	e.Size = Num(float64(*cur.Size))
	if b, ok := GrowthBaseline(cur, hist); ok {
		e.Delta = Num(float64(*cur.Size - *b.Size))
		e.BaselineAge = cur.Time.Sub(b.Time).Seconds()
	} else {
		e.Delta = NoHistory("insufficient history")
	}
	return e
}

// BuildGrowthView derives each configured target's latest measurement,
// growth and largest growers from recorded growth history (FR-032). It never
// measures anything: status only reads history.
func BuildGrowthView(targets []GrowthTarget, recs []GrowthRecord, growers int) []GrowthTargetView {
	// Index each series once, so a baseline lookup visits only its own
	// series rather than all history for every subdirectory.
	series := map[growthKey][]GrowthRecord{}
	for _, r := range recs {
		k := growthKey{r.Label, r.Def, r.Subdir}
		series[k] = append(series[k], r)
	}
	var out []GrowthTargetView
	for _, t := range targets {
		v := GrowthTargetView{Label: t.Label, AlertSize: t.AlertSize}
		var latest *GrowthRecord
		for i := range recs {
			r := &recs[i]
			if r.Label == t.Label && r.Def == t.Def && r.Subdir == "" && (latest == nil || r.Time.After(latest.Time)) {
				latest = r
			}
		}
		if latest == nil {
			v.Total = GrowthEntry{Size: Missing("not measured yet (watch measures every growth_interval)"), Delta: NoHistory("not measured yet")}
			out = append(out, v)
			continue
		}
		v.Total = growthEntry(*latest, series[growthKey{t.Label, t.Def, ""}])
		for _, r := range recs {
			if r.Label == t.Label && r.Def == t.Def && r.Subdir != "" && r.Time.Equal(latest.Time) {
				v.Subdirs = append(v.Subdirs, growthEntry(r, series[growthKey{r.Label, r.Def, r.Subdir}]))
			}
		}
		for _, s := range v.Subdirs {
			if s.Delta.OK() && s.Delta.Num > 0 {
				v.Growers = append(v.Growers, s)
			}
		}
		sort.SliceStable(v.Growers, func(i, j int) bool { return v.Growers[i].Delta.Num > v.Growers[j].Delta.Num })
		if len(v.Growers) > growers {
			v.Growers = v.Growers[:growers]
		}
		out = append(out, v)
	}
	return out
}

// growthCand is a subdirectory observation competing for the per-target
// bound: held when its subject is already in a warning tier.
type growthCand struct {
	o     alert.Observation
	held  bool
	delta float64
}

// carryGrowthSubjects keeps the target's subdirectory subjects that prev holds
// in a warning tier but this measurement does not observe (alert.Evaluate
// drops absent subjects), like carryAgentSubjects: unreadable, retaining the
// tier (FR-021), when the latest measurement failed or the subdirectory has
// no growth reading; otherwise the subdirectory is gone and gets a recovery
// observation, so the warning clears only through clear_samples.
func carryGrowthSubjects(v GrowthTargetView, prev map[string]alert.SubjectState, observed []growthCand) []growthCand {
	prefix := GrowthSubject(v.Label, "") + "/"
	seen := map[string]bool{}
	for _, c := range observed {
		seen[c.o.Subject] = true
	}
	present := map[string]bool{}
	for _, e := range v.Subdirs {
		present[GrowthSubject(v.Label, e.Subdir)] = true
	}
	var keys []string
	for k, st := range prev {
		if strings.HasPrefix(k, prefix) && !seen[k] && st.Tier > alert.OK {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []growthCand
	for _, k := range keys {
		switch {
		case v.Total.Status != "":
			out = append(out, growthCand{o: alert.Observation{Subject: k, Readable: false, Reason: "measurement " + v.Total.Status}, held: true})
		case present[k]:
			out = append(out, growthCand{o: alert.Observation{Subject: k, Readable: false, Reason: "growth unavailable"}, held: true})
		default:
			out = append(out, growthCand{o: alert.Observation{Subject: k, Readable: true,
				Cond: alert.Conditions{WarnClear: true, CritClear: true}, Value: "not in the latest measurement"}, held: true})
		}
	}
	return out
}

// growthSubdirSubjects bounds the subdirectory subjects observed per target,
// so the alert state recorded with each sample stays well inside a history
// line however many subdirectories a pattern matches (FR-024).
const growthSubdirSubjects = 32

// GrowthObservations maps growth to alert observations: warning at or over
// the target's alert size (FR-018). A failed latest measurement is
// unreadable; growth lacking history is not observed (FR-017). Growth is
// never a host metric. A subdirectory is observed only while it is not clear
// of the alert size (its growth is at or over the recovery threshold) or its
// subject in prev is in a warning tier, so a warning still recovers through
// clear_samples; subdirectories already in a warning tier come first, then
// the largest growth, at most growthSubdirSubjects per target.
func GrowthObservations(views []GrowthTargetView, margin float64, prev map[string]alert.SubjectState) []alert.Observation {
	var obs []alert.Observation
	observe := func(label string, e GrowthEntry, alertSize int64) (alert.Observation, bool) {
		subject := GrowthSubject(label, e.Subdir)
		switch {
		case e.Status != "":
			return alert.Observation{Subject: subject, Readable: false, Reason: "measurement " + e.Status}, true
		case e.Delta.OK():
			r := alert.Rule{Direction: alert.Higher, Warning: f64(float64(alertSize)), Margin: margin}
			return alert.Observation{Subject: subject, Readable: true, Cond: r.Eval(e.Delta.Num), Value: e.Delta.Num,
				WarnThreshold: float64(alertSize)}, true
		}
		return alert.Observation{}, false
	}
	for _, v := range views {
		if v.Total.Measured.IsZero() {
			continue
		}
		if o, ok := observe(v.Label, v.Total, v.AlertSize); ok {
			obs = append(obs, o)
		}
		var cands []growthCand
		for _, s := range v.Subdirs {
			o, ok := observe(v.Label, s, v.AlertSize)
			if !ok {
				continue
			}
			held := prev[o.Subject].Tier > alert.OK
			if !held && o.Cond.WarnClear {
				continue // quiet: nothing to report or recover
			}
			cands = append(cands, growthCand{o, held, s.Delta.Num})
		}
		cands = append(cands, carryGrowthSubjects(v, prev, cands)...)
		sort.SliceStable(cands, func(i, j int) bool {
			if cands[i].held != cands[j].held {
				return cands[i].held
			}
			if cands[i].delta != cands[j].delta {
				return cands[i].delta > cands[j].delta
			}
			return cands[i].o.Subject < cands[j].o.Subject
		})
		if len(cands) > growthSubdirSubjects {
			cands = cands[:growthSubdirSubjects]
		}
		for _, c := range cands {
			obs = append(obs, c.o)
		}
	}
	return obs
}
