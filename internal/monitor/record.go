package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
)

// RecordVersion is the history record schema version (data-model.md).
const RecordVersion = 1

// Record is one sample-series history line (data-model.md "History record").
type Record struct {
	LossClaims []LossClaim    `json:"loss_claims,omitempty"`
	LossMaxGap *time.Duration `json:"loss_max_gap_ns,omitempty"`
	LossScopes []LossScope    `json:"loss_scopes,omitempty"`

	V        int           `json:"v"`
	Type     string        `json:"type"`
	Interval float64       `json:"interval"` // watch interval, seconds
	Boot     string        `json:"boot"`
	Sample   Sample        `json:"sample"`
	Events   []alert.Event `json:"events"`
	State    alert.State   `json:"state"`
}

// Use a non-pointer field so encoding/json calls UnmarshalJSON even for
// null. Only an omitted field may leave value nil.
type lossField[T any] struct {
	value *T
}

func (f *lossField[T]) UnmarshalJSON(data []byte) error {
	if f.value != nil {
		return errors.New("repeated loss field")
	}
	if err := json.Unmarshal(data, &f.value); err != nil {
		return err
	}
	if f.value == nil {
		return errors.New("null loss field")
	}
	return nil
}

// encoding/json merges repeated objects and overwrites scalars. Check
// decoded keys before that can combine evidence from different readings.
// State subjects are map keys (case-sensitive paths), not struct fields.
func checkRecordKeys(dec *json.Decoder, parent string) error {
	token, err := dec.Token()
	if err != nil {
		return err
	}
	switch token {
	case json.Delim('{'):
		seen := make(map[string]bool)
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name := key.(string)
			if parent != "subjects" {
				// The two non-ASCII runes that fold to ASCII struct tags.
				name = strings.ToLower(strings.ReplaceAll(name, "ſ", "s"))
			}
			if seen[name] {
				return errors.New("repeated history field")
			}
			seen[name] = true
			if err := checkRecordKeys(dec, name); err != nil {
				return err
			}
		}
	case json.Delim('['):
		for dec.More() {
			if err := checkRecordKeys(dec, ""); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	_, err = dec.Token()
	return err
}

// encoding/json silently replaces malformed UTF-8 and isolated UTF-16
// surrogates. Check the wire bytes before decoding keys or values.
func validHistoryUnicode(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for {
		i := bytes.IndexByte(data, '\\')
		if i < 0 {
			return true
		}
		data = data[i+1:]
		if len(data) == 0 {
			return false
		}
		if data[0] != 'u' {
			data = data[1:]
			continue
		}
		if len(data) < 5 {
			return false
		}
		n, err := strconv.ParseUint(string(data[1:5]), 16, 16)
		if err != nil {
			return false
		}
		data = data[5:]
		if n < 0xd800 || n > 0xdfff {
			continue
		}
		if n >= 0xdc00 || len(data) < 6 || !bytes.HasPrefix(data, []byte(`\u`)) {
			return false
		}
		low, err := strconv.ParseUint(string(data[2:6]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		data = data[6:]
	}
}

func (r *Record) UnmarshalJSON(data []byte) error {
	if !validHistoryUnicode(data) {
		return errors.New("invalid history Unicode")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := checkRecordKeys(dec, ""); err != nil {
		return err
	}
	type plain Record
	var wire struct {
		plain
		Claims lossField[[]LossClaim]   `json:"loss_claims"`
		Gap    lossField[time.Duration] `json:"loss_max_gap_ns"`
		Scopes lossField[[]LossScope]   `json:"loss_scopes"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*r = Record(wire.plain)
	r.LossMaxGap = wire.Gap.value
	if wire.Claims.value != nil {
		r.LossClaims = *wire.Claims.value
	}
	if wire.Scopes.value != nil {
		r.LossScopes = *wire.Scopes.value
	}
	return nil
}

func (x *LossScope) UnmarshalJSON(data []byte) error {
	var wire struct {
		Kind   lossField[string] `json:"kind"`
		Stamp  lossField[string] `json:"stamp"`
		Device lossField[uint64] `json:"device"`
		Bytes  lossField[int64]  `json:"bytes"`
		Gap    lossField[string] `json:"gap"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wire); err != nil {
		return err
	}
	if wire.Kind.value == nil {
		return errors.New("missing loss scope kind")
	}
	switch {
	case wire.Gap.value != nil && wire.Bytes.value == nil && wire.Device.value == nil && wire.Stamp.value == nil:
		*x = LossScope{Kind: *wire.Kind.value, Gap: *wire.Gap.value}
	case wire.Gap.value == nil && wire.Bytes.value != nil && wire.Device.value != nil && wire.Stamp.value != nil:
		*x = LossScope{Kind: *wire.Kind.value, Stamp: *wire.Stamp.value, Device: *wire.Device.value, Bytes: wire.Bytes.value}
	default:
		return errors.New("invalid loss scope fields")
	}
	return nil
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
	// Growth is the recorded growth series (increment C), oldest first.
	// Invalid growth lines count in Skipped and damaged ones in Damaged, so
	// they stop recording like damaged samples do.
	Growth []GrowthRecord
}

// growthLookback bounds the growth-series read: the longest retention, so
// every kept baseline is seen.
const growthLookback = 2160 * time.Hour

// LoadHistory reads sample records since the given time (plus the newest
// segment) from an opened store. Records dated after now are skipped and
// counted (FR-027).
func LoadHistory(st *history.Store, since, now time.Time) HistoryView {
	return loadHistoryFrom(st, since, since, now)
}

// The previous sample can need a peak a full loss window before its own time.
const lossHistoryWindow = 2 * lossWindow

// DiagnosticHistory validates the same sample segments as watch. The sample
// time anchors both windows. The read time only sets the future cutoff.
func DiagnosticHistory(st *history.Store, at time.Time, window time.Duration, now time.Time) HistoryView {
	return loadHistoryFrom(st, sampleReadFrom(at, window), at.Add(-window), now)
}

func sampleReadFrom(at time.Time, window time.Duration) time.Time {
	return at.Add(-max(window, lossHistoryWindow))
}

func loadHistoryFrom(st *history.Store, readFrom, since, now time.Time) HistoryView {
	v := loadHistory(st, readFrom, since, now)
	if v.Available && v.Latest == nil {
		// No valid record in the read window (for example a crash just after
		// the UTC day boundary left only a partial line): scan back at most one
		// more day for still-usable state (decision-20). Whether that state is
		// stale is decided by alert.IsStale, as for any other record.
		if w := loadHistory(st, since.Add(-24*time.Hour), since, now); w.Available && w.Latest != nil {
			v = w
		}
	}
	if v.Available {
		v = loadGrowth(st, v, since.Add(-growthLookback), now)
	}
	return v
}

// loadGrowth adds the growth series to v. Records dated after now, or
// failing validation, are skipped and counted.
func loadGrowth(st *history.Store, v HistoryView, since, now time.Time) HistoryView {
	lines, err := st.Read(history.SeriesGrowth, since)
	if err != nil {
		return HistoryView{Reason: err.Error()}
	}
	if len(lines.Refused) > 0 {
		return HistoryView{Reason: "history segment failed its checks: " + lines.Refused[0], Refused: lines.Refused}
	}
	v.Damaged += lines.Damaged
	v.InProgress = v.InProgress || lines.InProgress
	for _, ln := range lines.Lines {
		var r GrowthRecord
		if !validHistoryUnicode(ln) || json.Unmarshal(ln, &r) != nil || !validGrowth(r, now) {
			v.Skipped++
			continue
		}
		v.Growth = append(v.Growth, r)
	}
	sort.SliceStable(v.Growth, func(i, j int) bool { return v.Growth[i].Time.Before(v.Growth[j].Time) })
	return v
}

// loadHistory reads sample records from segments on or after readFrom's day
// (plus the newest segment); samples on or after since feed derivation.
func loadHistory(st *history.Store, readFrom, since, now time.Time) HistoryView {
	lines, err := st.Read(history.SeriesSample, readFrom)
	if err != nil {
		return HistoryView{Reason: err.Error()}
	}
	return decodeSamples(lines, since, now)
}

func decodeSamples(lines history.Lines, since, now time.Time) HistoryView {
	v := HistoryView{Available: true}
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
		r.Sample.recordInterval = r.State.Interval
		if r.LossMaxGap != nil {
			r.Sample.recordMaxGap = *r.LossMaxGap
		}
		r.Sample.LossScopes = r.LossScopes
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
// state, a platform, matching intervals, a state map and valid
// value availabilities.
func validRecord(r Record) bool {
	if r.V != RecordVersion || r.Type != "sample" || r.Sample.Time.IsZero() || r.Sample.Platform == "" || r.Boot == "" ||
		r.Boot != r.Sample.Boot || r.State.Boot != r.Boot || !r.State.Time.Equal(r.Sample.Time) ||
		r.State.Subjects == nil || math.IsNaN(r.Interval) || r.Interval < 10 || r.Interval > 3600 ||
		time.Duration(math.Round(r.Interval*float64(time.Second))) != r.State.Interval {
		return false
	}
	for _, e := range r.Events {
		if !validEvent(e, r.Sample.Time) {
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
	return validLoss(r) && validMetrics(r.Sample)
}

// validEvent enforces the event schema (data-model.md AlertEvent): recorded
// with its own sample, a subject, a known kind and a real change between
// valid values of that kind.
func validEvent(e alert.Event, sampleTime time.Time) bool {
	if !e.Time.Equal(sampleTime) || e.Subject == "" || e.From == e.To {
		return false
	}
	tiers := map[string]bool{"ok": true, "warning": true, "critical": true}
	avail := map[string]bool{"readable": true, "unreadable": true}
	switch e.Kind {
	case alert.KindTier:
		return tiers[e.From] && tiers[e.To]
	case alert.KindAvailability:
		return avail[e.From] && avail[e.To]
	}
	return false
}

// metricRange is the allowed range of an available numeric host metric.
type metricRange struct{ min, max float64 }

var (
	nonNegative = metricRange{0, math.MaxFloat64}
	ratio       = metricRange{0, 1}
)

// rangeOf returns the boundary for a metric name (data-model.md Sample): shares
// and CPU use are ratios; loads, bytes and counts are non-negative.
func rangeOf(name string) metricRange {
	if name == "open_files.share" {
		// Usage can genuinely exceed a lowered system limit.
		return nonNegative
	}
	if name == "cpu_use" || strings.HasSuffix(name, "_share") || strings.HasSuffix(name, ".share") {
		return ratio
	}
	return nonNegative
}

// Keys identify targets, while several targets may share a device.
// JSON replaces invalid UTF-8, which can collapse distinct keys on disk.
func validFilesystemKeys(filesystems []Filesystem) bool {
	seen := make(map[string]bool, len(filesystems))
	for _, f := range filesystems {
		if seen[f.Key] || !utf8.ValidString(f.Key) {
			return false
		}
		seen[f.Key] = true
	}
	return true
}

// validMetrics type- and range-checks every host metric and the cross-field
// invariants a real sample always satisfies.
func validMetrics(s Sample) bool {
	if !validFilesystemKeys(s.Filesystems) {
		return false
	}
	for _, m := range s.Metrics() {
		v := m.Value
		switch v.Avail {
		case Avail:
			if m.Name == "memory.pressure" {
				if v.Text != "normal" && v.Text != "warning" && v.Text != "critical" {
					return false
				}
				continue
			}
			rg := rangeOf(m.Name)
			if v.Text != "" || math.IsNaN(v.Num) || math.IsInf(v.Num, 0) || v.Num < rg.min || v.Num > rg.max {
				return false
			}
		case Unavailable, InsufficientHx, NotApplicable:
		case "":
			// Records written before the kernel-zone counter existed (increment
			// A) have no kernel_zone; they stay valid.
			if m.Name != "kernel_zone.count" {
				return false
			}
		default:
			return false
		}
	}
	le := func(a, b Value) bool { return !a.OK() || !b.OK() || a.Num <= b.Num }
	if !le(s.Swap.Used, s.Swap.Total) || !le(s.Memory.Available, s.Memory.Physical) || !le(s.Memory.Wired, s.Memory.Physical) {
		return false
	}
	for _, f := range s.Filesystems {
		if !validExactBytes(f.Total, f.ExactTotal) || !validExactBytes(f.Available, f.ExactAvailable) {
			return false
		}
		if f.ExactTotal != 0 && f.ExactAvailable > f.ExactTotal {
			return false
		}
		if !le(f.Free, f.Total) || !le(f.Available, f.Total) || !le(f.Available, f.Free) {
			return false
		}
	}
	return validAgents(s.Agents) && validProbe(s.Probe)
}

// validProbe checks a recorded probe projection: a known outcome and reason
// category, a plausible status, a finite non-negative latency, and no
// address (FR-036).
func validProbe(p *ProbeResult) bool {
	if p == nil {
		return true
	}
	reasons := map[string]bool{ProbeReasonOK: true, ProbeReasonStatus: true, ProbeReasonTimeout: true,
		ProbeReasonRefused: true, ProbeReasonRedirect: true, ProbeReasonError: true}
	switch {
	case p.Address != "" || p.Timeout != 0:
		return false
	case p.Outcome != ProbeOK && p.Outcome != ProbeCritical:
		return false
	case !reasons[p.Reason] || (p.Outcome == ProbeOK) != (p.Reason == ProbeReasonOK):
		return false
	case p.HTTPStatus < 0 || p.HTTPStatus > 999:
		return false
	}
	return !math.IsNaN(p.Latency) && !math.IsInf(p.Latency, 0) && p.Latency >= 0
}

// validAgents checks a recorded agent view: a known availability and, for
// each entry, a positive pid and non-negative finite numbers.
func validAgents(v *AgentView) bool {
	if v == nil {
		return true
	}
	switch v.Avail {
	case Avail:
	case Unavailable:
		return v.Reason != ""
	default:
		return false
	}
	if v.FilesMeasured < 0 {
		return false
	}
	num := func(x Value) bool {
		switch x.Avail {
		case Avail:
			return x.Text == "" && !math.IsNaN(x.Num) && !math.IsInf(x.Num, 0) && x.Num >= 0
		case Unavailable:
			return x.Reason != ""
		}
		return false
	}
	for _, h := range v.Harnesses {
		if h.Harness == "" || h.Processes < 0 || h.Sessions < 0 || !num(h.RSS) {
			return false
		}
	}
	for _, e := range v.Entries {
		if e.Identity.PID <= 0 || e.Harness == "" || !num(e.RSS) || !num(e.CPUCores) || !num(e.OpenFiles) {
			return false
		}
	}
	return true
}

// OpenHistory opens history read-only for display; an absent directory is
// reported as unavailable, not as an error.
func OpenHistory(stateDir string, since, now time.Time) HistoryView {
	return openHistory(stateDir, since, since, now)
}

func openHistory(stateDir string, readFrom, since, now time.Time) HistoryView {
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
	return loadHistoryFrom(st, readFrom, since, now)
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
