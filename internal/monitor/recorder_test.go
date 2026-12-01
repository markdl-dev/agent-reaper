package monitor

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func privateState(t *testing.T) *state.Dir {
	t.Helper()
	p := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := state.Open(p, false)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func recorder(d *state.Dir) *Recorder {
	return &Recorder{Dir: d, Params: alert.Params{ClearSamples: 2, Cooldown: time.Hour, MaxGap: 5 * time.Minute},
		Interval: time.Minute, Retention: 14 * 24 * time.Hour, Cap: 64 << 20, Window: 2 * time.Hour}
}

func loadObs(v float64) []alert.Observation {
	r := alert.Rule{Direction: alert.Higher, Warning: f64(2), Critical: f64(4), Margin: 0.1}
	return []alert.Observation{numeric(SubjLoad, r, v)}
}

func at(i int) Sample {
	s := healthy()
	s.Time = fixedNow.Add(time.Duration(i) * time.Minute)
	return s
}

func TestRecorderAppendsAndCarriesState(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	res := r.Record(at(0), fixed(loadObs(2.5)))
	if !res.Recorded || len(res.Events) != 1 || res.Events[0].To != "warning" {
		t.Fatalf("first = %+v", res)
	}
	res = r.Record(at(1), fixed(loadObs(2.5)))
	if !res.Recorded || len(res.Events) != 0 || res.State.Subjects[SubjLoad].Tier != alert.Warning {
		t.Fatalf("second (state re-read from history) = %+v", res)
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if !v.Available || v.Records != 2 || v.Latest == nil || v.Latest.Interval != 60 || len(v.Events) != 1 {
		t.Fatalf("history = %+v", v)
	}
}

func TestRecorderLockBusyRecordsNothing(t *testing.T) {
	d := privateState(t)
	lock, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	res := recorder(d).Record(at(0), fixed(loadObs(2.5)))
	lock.Release()
	if res.Recorded || !strings.Contains(res.Reason, "busy") {
		t.Fatalf("busy = %+v", res)
	}
	if _, err := os.Lstat(filepath.Join(d.Path, history.DirName)); !os.IsNotExist(err) {
		t.Fatal("history created while the lock was busy")
	}
}

func TestRecorderHistoryCheckFailureWritesNothing(t *testing.T) {
	d := privateState(t)
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("x\n"), 0o600)
	os.Mkdir(filepath.Join(d.Path, history.DirName), 0o700)
	name := "s-" + fixedNow.Format("20060102") + "-0001.jsonl"
	if err := os.Link(outside, filepath.Join(d.Path, history.DirName, name)); err != nil {
		t.Fatal(err)
	}
	res := recorder(d).Record(at(0), fixed(loadObs(2.5)))
	if res.Recorded || !strings.Contains(res.Reason, "checks") {
		t.Fatalf("hard-linked segment = %+v", res)
	}
	if b, _ := os.ReadFile(outside); string(b) != "x\n" {
		t.Fatalf("outside file modified: %q", b)
	}
}

// Concurrent recorders on one state directory never duplicate events or
// regress history: transitions are computed from the state re-read under the
// lock, and a sample not newer than the latest record is refused.
func TestConcurrentRecorders(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(2.5))) // warning
	var wg sync.WaitGroup
	var mu sync.Mutex
	recorded, refused := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for try := 0; try < 200; try++ {
				res := r.Record(at(1), fixed(loadObs(2.5)))
				mu.Lock()
				switch {
				case res.Recorded:
					recorded++
				case strings.Contains(res.Reason, "newer sample"):
					refused++
				default:
					mu.Unlock()
					time.Sleep(5 * time.Millisecond) // lock busy: retry
					continue
				}
				mu.Unlock()
				return
			}
		}()
	}
	wg.Wait()
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if recorded != 1 || refused != 7 || v.Records != 2 {
		t.Fatalf("recorded %d refused %d, history records %d", recorded, refused, v.Records)
	}
	if len(v.Events) != 1 {
		t.Fatalf("events = %+v, want only the initial warning", v.Events)
	}
}

// Review pass 2: an older sample (overlapping watch) is refused under the lock.
func TestRecorderRefusesOlderSample(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	if res := r.Record(at(5), fixed(loadObs(1))); !res.Recorded {
		t.Fatal(res.Reason)
	}
	res := r.Record(at(4), fixed(loadObs(2.5)))
	if res.Recorded || !strings.Contains(res.Reason, "newer sample") {
		t.Fatalf("older sample = %+v", res)
	}
}

// Review pass 2: an unsafe growth segment also stops recording.
func TestRecorderPreflightsGrowthSegments(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(1)))
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("x\n"), 0o600)
	os.Symlink(outside, filepath.Join(d.Path, history.DirName, "g-20261101-0001.jsonl"))
	res := r.Record(at(1), fixed(loadObs(1)))
	if res.Recorded || !strings.Contains(res.Reason, "g-20261101-0001.jsonl") {
		t.Fatalf("unsafe growth segment = %+v", res)
	}
	// status shows history unavailable too (every series is verified).
	if v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour)); v.Available || !strings.Contains(v.Reason, "g-20261101-0001.jsonl") {
		t.Fatalf("history view = %+v", v)
	}
}

// Review pass 2/18: boot identities cannot reappear after being left (A, B,
// A); the reversed record is skipped, and that damaged state then stops
// recording (constitution v1.2.0 Principle I).
func TestLoadHistoryBootReversalSkipped(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	for i, boot := range []string{"A", "B", "A"} {
		s := at(i)
		s.Boot = boot
		if res := r.Record(s, fixed(loadObs(1))); !res.Recorded {
			t.Fatal(res.Reason)
		}
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Records != 2 || v.Skipped != 1 {
		t.Fatalf("records %d skipped %d, want 2 and 1", v.Records, v.Skipped)
	}
	s := at(3)
	s.Boot = "B"
	if res := r.Record(s, fixed(loadObs(1))); res.Recorded || !strings.Contains(res.Reason, "damaged or invalid") {
		t.Fatalf("record over damaged history = %+v", res)
	}
}

// Review pass 1: a segment failing its checks makes history unavailable for
// display, with the reason.
func TestLoadHistoryRefusedIsUnavailable(t *testing.T) {
	d := privateState(t)
	recorder(d).Record(at(0), fixed(loadObs(1)))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	os.Chmod(seg, 0o644)
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Available || !strings.Contains(v.Reason, "failed its checks") || len(v.Refused) != 1 {
		t.Fatalf("history view = %+v", v)
	}
}

func TestSamplePlatformIncludesArch(t *testing.T) {
	src := darwinFake()
	src.GOARCH = "arm64"
	if s := collector(src).Collect(context.Background()); s.Platform != "darwin/arm64" {
		t.Fatalf("platform = %q", s.Platform)
	}
}

// Review pass 4: a record dated more than 24 h after the sample (large
// backwards clock jump) still blocks appending the older sample.
func TestRecorderSeesFarFutureRecords(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	if res := r.Record(at(3*24*60), fixed(loadObs(1))); !res.Recorded {
		t.Fatal(res.Reason)
	}
	res := r.Record(at(0), fixed(loadObs(1)))
	if res.Recorded || !strings.Contains(res.Reason, "newer sample") {
		t.Fatalf("older sample after a 3-day clock jump = %+v", res)
	}
}

// Review pass 5: a syntactically valid but incomplete record is skipped and
// never becomes the latest state.
func TestIncompleteRecordSkipped(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(2.5)))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	f, _ := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"v":1,"type":"sample","boot":"b","sample":{"time":"` + fixedNow.Add(time.Minute).Format(time.RFC3339) + `","boot":"b"}}` + "\n")
	f.Close()
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Records != 1 || v.Skipped != 1 || v.Latest == nil || !v.Latest.Sample.Time.Equal(fixedNow) {
		t.Fatalf("history = records %d skipped %d latest %+v", v.Records, v.Skipped, v.Latest)
	}
}

// Review pass 6: a sample without a boot identity is shown but never
// recorded, so later records from the real boot are never skipped.
func TestRecorderRefusesEmptyBoot(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(2.5)))
	s := at(1)
	s.Boot = ""
	if res := r.Record(s, fixed(loadObs(2.5))); res.Recorded || !strings.Contains(res.Reason, "boot identity") {
		t.Fatalf("empty boot = %+v", res)
	}
	if res := r.Record(at(2), fixed(loadObs(2.5))); !res.Recorded || len(res.Events) != 0 {
		t.Fatalf("after empty boot = %+v (state must continue)", res)
	}
}

// Review pass 6: an "ok" value without a value is damaged.
func TestOKValueWithoutValueRejected(t *testing.T) {
	var v Value
	for _, in := range []string{`{"availability":"ok"}`, `{"value":null,"availability":"ok"}`, `{"value":"","availability":"ok"}`} {
		if err := json.Unmarshal([]byte(in), &v); err == nil {
			t.Errorf("%s decoded", in)
		}
	}
	if err := json.Unmarshal([]byte(`{"value":0,"availability":"ok"}`), &v); err != nil || !v.OK() {
		t.Fatalf("explicit zero = %+v %v", v, err)
	}
}

// Review pass 7: future subject timestamps make a record invalid.
func TestFutureCooldownTimestampRejected(t *testing.T) {
	r := Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60,
		Sample: Sample{Time: fixedNow, Boot: "b", Platform: "darwin/arm64"},
		State:  alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{"load": {ReportedAt: fixedNow.Add(time.Hour)}}}}
	if validRecord(r) {
		t.Fatal("future reported_at accepted")
	}
	r.State.Subjects["load"] = alert.SubjectState{ReportedAt: fixedNow}
	r.Sample = healthy()
	r.Sample.Time, r.State.Time = fixedNow, fixedNow
	if !validRecord(r) {
		t.Fatal("valid record rejected")
	}
}

func TestFSTargetsRootHome(t *testing.T) {
	if ts := FSTargets(policy.Default(), "/"); ts[0].Path != "/" {
		t.Fatalf("root home target = %q", ts[0].Path)
	}
}

// Review pass 8: a nested state interval that disagrees with the record's
// interval makes the record invalid.
func TestStateIntervalMismatchRejected(t *testing.T) {
	r := Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
		State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}}
	if !validRecord(r) {
		t.Fatal("consistent record rejected")
	}
	r.State.Interval = 30 * 24 * time.Hour
	if validRecord(r) {
		t.Fatal("mismatched state interval accepted")
	}
}

// fixed returns an evaluator that ignores history and yields obs.
func fixed(obs []alert.Observation) Evaluator {
	return func(s Sample, hv HistoryView) View { return View{Sample: s, Observations: obs} }
}

// Review pass 9: observations are computed from history re-read under the
// lock, so a concurrent recorder's newer data is seen.
func TestRecorderEvaluatesUnderLock(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(1)))
	var seen int
	res := r.Record(at(1), func(s Sample, hv HistoryView) View {
		seen = hv.Records
		return View{Sample: s, Observations: loadObs(1)}
	})
	if !res.Recorded || seen != 1 || res.View == nil {
		t.Fatalf("evaluator saw %d records; result %+v", seen, res)
	}
}

// Review pass 10: an ok numeric metric encoded as text, or an invalid
// pressure category, makes the record invalid.
func TestRecordValueTypesValidated(t *testing.T) {
	base := func() Record {
		return Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
			State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}}
	}
	r := base()
	if !validRecord(r) {
		t.Fatal("valid record rejected")
	}
	r.Sample.Swap.Swapouts = Cat("11")
	if validRecord(r) {
		t.Fatal("text-typed numeric metric accepted")
	}
	r = base()
	r.Sample.Memory.Pressure = Cat("purple")
	if validRecord(r) {
		t.Fatal("invalid pressure category accepted")
	}
}

// Review pass 11: record invariants — interval bounds, future events, all
// filesystem values; the latest record feeds swap-out comparison.
func TestRecordInvariantsPass11(t *testing.T) {
	base := func() Record {
		return Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
			State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}}
	}
	r := base()
	r.Interval, r.State.Interval = 86400, 24*time.Hour
	if validRecord(r) {
		t.Fatal("24 h interval accepted")
	}
	r = base()
	r.Events = []alert.Event{{Time: fixedNow.Add(time.Minute)}}
	if validRecord(r) {
		t.Fatal("future event accepted")
	}
	r = base()
	r.Sample.Filesystems[0].Available = Cat("lots")
	if validRecord(r) {
		t.Fatal("text-typed filesystem value accepted")
	}
}

func TestLatestFeedsSwapoutComparison(t *testing.T) {
	d := privateState(t)
	recorder(d).Record(at(0), fixed(loadObs(1)))
	cur := at(180) // 3 h later, outside the read window
	cur.Swap.Swapouts = Num(99)
	v := OpenHistory(d.Path, cur.Time.Add(-65*time.Minute), cur.Time)
	if len(v.Samples) != 1 {
		t.Fatalf("samples = %d, want the latest record", len(v.Samples))
	}
	if dv := Derive(cur, v.Samples, time.Hour); dv.SwapoutsGrew.Text != "yes" {
		t.Fatalf("swapouts grew = %+v", dv.SwapoutsGrew)
	}
}

// Review pass 12: negative recovery counters make a record invalid.
func TestNegativeRecoveryRejected(t *testing.T) {
	r := Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
		State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{"load": {Recovery: -5}}}}
	if validRecord(r) {
		t.Fatal("negative recovery accepted")
	}
}

// Review pass 13: recovery counters above the clear_samples bound are invalid.
func TestOversizedRecoveryRejected(t *testing.T) {
	r := Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
		State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{"load": {Recovery: 1 << 62}}}}
	if validRecord(r) {
		t.Fatal("oversized recovery accepted")
	}
	r.State.Subjects["load"] = alert.SubjectState{Recovery: 1}
	if !validRecord(r) {
		t.Fatal("legitimate recovery rejected")
	}
}

// Review pass 15: the returned view reflects history after this append.
func TestRecordedViewHistoryIsFresh(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	res := r.Record(at(0), fixed(loadObs(1)))
	if res.View == nil || res.View.History.Records != 1 || res.View.History.Latest == nil || !res.View.History.Latest.Sample.Time.Equal(fixedNow) {
		t.Fatalf("view history after first record = %+v", res.View)
	}
}

// Review pass 17: an unreadable history (read error) refuses recording, as
// does a refused segment; a readable empty history is recordable.
func TestRecordableGuard(t *testing.T) {
	if r, ok := recordable(HistoryView{Reason: "read samples: input/output error"}); ok || !strings.Contains(r, "history unavailable") {
		t.Fatalf("read error = %q %v", r, ok)
	}
	if r, ok := recordable(HistoryView{Available: true, Refused: []string{"s-x"}}); ok || !strings.Contains(r, "failed its checks") {
		t.Fatalf("refused = %q %v", r, ok)
	}
	if _, ok := recordable(HistoryView{Available: true}); !ok {
		t.Fatal("empty readable history refused")
	}
}

// Review pass 18 (P1): damaged or invalid records stop recording and nothing
// is appended or pruned.
func TestDamagedHistoryStopsRecording(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(1)))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	f, _ := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString("{not json}\n")
	f.Close()
	before, _ := os.ReadFile(seg)
	res := r.Record(at(1), fixed(loadObs(1)))
	if res.Recorded || !strings.Contains(res.Reason, "damaged or invalid") {
		t.Fatalf("record over damaged history = %+v", res)
	}
	after, _ := os.ReadFile(seg)
	if string(before) != string(after) {
		t.Fatal("damaged segment was modified")
	}
	if got := recordedSegments(t, d.Path); got != 1 {
		t.Fatalf("segments = %d, want no new segment", got)
	}
}

// A crash remnant (unterminated final line) does not stop recording: the
// append path starts a new segment.
func TestCrashTailDoesNotStopRecording(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(1)))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	f, _ := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"v":1,"partial`)
	f.Close()
	if res := r.Record(at(1), fixed(loadObs(1))); !res.Recorded {
		t.Fatalf("crash tail stopped recording: %+v", res)
	}
}

func recordedSegments(t *testing.T, state string) int {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(state, history.DirName))
	return len(ents)
}

// Pass 22 (P1): recording continues after a crash remnant was rolled over.
func TestRecordingContinuesAfterRolledCrashTail(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), fixed(loadObs(1)))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	f, _ := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"v":1,"partial`)
	f.Close()
	for i := 1; i <= 3; i++ {
		if res := r.Record(at(i), fixed(loadObs(1))); !res.Recorded {
			t.Fatalf("sample %d after crash: %+v", i, res)
		}
	}
}

// Decision-20: a crash at the day boundary does not lose still-fresh state
// from the previous day (bounded backward scan).
func TestPriorDayStateRecoveredAfterBoundaryCrash(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Interval = time.Hour
	day := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	s0 := healthy()
	s0.Time = day.Add(23*time.Hour + 10*time.Minute)
	if res := r.Record(s0, fixed(loadObs(2.5))); !res.Recorded || len(res.Events) != 1 {
		t.Fatalf("seed = %+v", res)
	}
	// Crash at 00:10 leaves the next day's segment with only a partial line.
	next := filepath.Join(d.Path, history.DirName, "s-20261130-0001.jsonl")
	os.WriteFile(next, []byte(`{"v":1,"partial`), 0o600)
	os.Chmod(next, 0o600)
	now := day.Add(25*time.Hour + 5*time.Minute) // 01:05, 115 min later
	v := OpenHistory(d.Path, now.Add(-65*time.Minute), now)
	if v.Latest == nil || !v.Latest.Sample.Time.Equal(s0.Time) {
		t.Fatalf("latest = %+v", v.Latest)
	}
	s1 := healthy()
	s1.Time = now
	res := r.Record(s1, fixed(loadObs(2.5)))
	if !res.Recorded || len(res.Events) != 0 {
		t.Fatalf("after boundary crash = %+v (warning must continue, no duplicate event)", res)
	}
}

// Pass 23: a valid record written after collection started is not treated as
// future-dated when history is read at read time.
func TestReadTimeCutoff(t *testing.T) {
	d := privateState(t)
	recorder(d).Record(at(5), fixed(loadObs(1)))
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(5*time.Minute)) // read after the record
	if v.Skipped != 0 || v.Latest == nil {
		t.Fatalf("history = %+v", v)
	}
}

// Pass 21/23: a recovery streak at the maximum is impossible.
func TestRecoveryAtMaxRejected(t *testing.T) {
	r := Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(),
		State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{"load": {Recovery: maxClearSamples}}}}
	if validRecord(r) {
		t.Fatal("recovery == max accepted")
	}
}

// Fresh-cycle pass 1: the history record boundary matrix. Every row is a
// damaged-but-parsable record that must be rejected (skipped and counted),
// so it can never become state, a derivation baseline or a displayed event.
func TestRecordBoundaryMatrix(t *testing.T) {
	base := func() Record {
		ev := alert.Event{Time: fixedNow, Subject: "load", Kind: alert.KindTier, From: "ok", To: "warning"}
		return Record{V: RecordVersion, Type: "sample", Boot: "b", Interval: 60, Sample: healthy(), Events: []alert.Event{ev},
			State: alert.State{Time: fixedNow, Boot: "b", Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}}
	}
	if !validRecord(base()) {
		t.Fatal("valid baseline rejected")
	}
	rows := []struct {
		name string
		mut  func(*Record)
	}{
		{"event backdated", func(r *Record) { r.Events[0].Time = fixedNow.Add(-time.Minute) }},
		{"event zero time", func(r *Record) { r.Events[0].Time = time.Time{} }},
		{"event future", func(r *Record) { r.Events[0].Time = fixedNow.Add(time.Minute) }},
		{"event empty subject", func(r *Record) { r.Events[0].Subject = "" }},
		{"event unknown kind", func(r *Record) { r.Events[0].Kind = "noise" }},
		{"event invalid tier", func(r *Record) { r.Events[0].To = "purple" }},
		{"event no change", func(r *Record) { r.Events[0].To = "ok" }},
		{"availability event with tier values", func(r *Record) { r.Events[0].Kind = alert.KindAvailability }},
		{"negative fs available", func(r *Record) { r.Sample.Filesystems[0].Available = Num(-1) }},
		{"fs available above total", func(r *Record) { r.Sample.Filesystems[0].Available = Num(2000e9) }},
		{"fs free share above 1", func(r *Record) { r.Sample.Filesystems[0].FreeShare = Num(1.5) }},
		{"negative load", func(r *Record) { r.Sample.Load.M1 = Num(-0.1) }},
		{"cpu use above 1", func(r *Record) { r.Sample.CPUUse = Num(1.2) }},
		{"available share negative", func(r *Record) { r.Sample.Memory.AvailableShare = Num(-0.1) }},
		{"available above physical", func(r *Record) { r.Sample.Memory.Available = Num(20e9) }},
		{"wired above physical", func(r *Record) { r.Sample.Memory.Wired = Num(20e9) }},
		{"swap used above total", func(r *Record) { r.Sample.Swap.Used = Num(5e9) }},
		{"negative swapouts", func(r *Record) { r.Sample.Swap.Swapouts = Num(-1) }},
		{"open files share negative", func(r *Record) { r.Sample.OpenFiles.Share = Num(-0.1) }},
		{"non-finite value", func(r *Record) { r.Sample.Swap.Total = Num(math.Inf(1)) }},
		{"invalid pressure", func(r *Record) { r.Sample.Memory.Pressure = Cat("purple") }},
		{"numeric metric as text", func(r *Record) { r.Sample.Swap.Swapouts = Cat("11") }},
		{"unknown availability", func(r *Record) { r.Sample.CPUUse = Value{Avail: "maybe"} }},
	}
	for _, row := range rows {
		r := base()
		row.mut(&r)
		if validRecord(r) {
			t.Errorf("%s: accepted", row.name)
		}
	}
}

// Fresh-cycle pass 2: a non-ok value needs a reason and carries no value.
func TestNonOKValueSchema(t *testing.T) {
	var v Value
	for _, in := range []string{`{"availability":"unavailable"}`, `{"availability":"not_applicable","reason":""}`, `{"value":3,"availability":"unavailable","reason":"x"}`} {
		if err := json.Unmarshal([]byte(in), &v); err == nil {
			t.Errorf("%s decoded", in)
		}
	}
	if err := json.Unmarshal([]byte(`{"availability":"unavailable","reason":"denied"}`), &v); err != nil || v.Reason != "denied" {
		t.Fatalf("valid non-ok = %+v %v", v, err)
	}
}

// Fresh-cycle pass 3: a truthful sample with open files above a lowered limit
// is recorded and stays valid history; a sample the readers would reject is
// never appended.
func TestCollectionAndValidationAgree(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	s := at(0)
	s.OpenFiles = OpenFiles{Num(1200), Num(1000), Num(1.2)}
	if res := r.Record(s, fixed(loadObs(1))); !res.Recorded {
		t.Fatalf("over-limit open files = %+v", res)
	}
	if res := r.Record(at(1), fixed(loadObs(1))); !res.Recorded {
		t.Fatalf("recording stopped after an over-limit sample: %+v", res)
	}
	bad := at(2)
	bad.Swap.Used = Num(9e9) // above total: impossible
	if res := r.Record(bad, fixed(loadObs(1))); res.Recorded || !strings.Contains(res.Reason, "failed history validation") {
		t.Fatalf("invalid sample = %+v", res)
	}
	if res := r.Record(at(3), fixed(loadObs(1))); !res.Recorded {
		t.Fatalf("recording stopped after a refused sample: %+v", res)
	}
}

// FR-024: history keeps only the recorded agent projection; display-only
// fields (name, role, flags, candidate, reason, suggestion, mode) are never
// written, and the recorded view is read back for persistence.
func TestRecorderAgentProjection(t *testing.T) {
	d := privateState(t)
	s := at(0)
	yes := true
	s.Agents = &AgentView{Avail: Avail, Harnesses: []HarnessTotal{{Harness: "claude-code", Processes: 1, RSS: Num(1 << 20)}},
		TopRSS: []string{"7:1"}, TopCPU: []string{}, TopFiles: []string{}, RunawaysMode: "report",
		Entries: []AgentEntry{{Identity: AgentIdentity{PID: 7, StartUS: 1, ExeHash: "ab"}, Name: "node-secret-name", Harness: "claude-code",
			Role: "subprocess", RSS: Num(1 << 20), CPUCores: Num(1.2), OpenFiles: Missing(NotMeasured), Flags: []string{FlagHighCPU},
			Exceeded: []string{"cpu ≥ 90%"}, Candidate: CandidateRunaway, CandidateReason: "reason-text",
			Suggestion: "agent-reaper plan --runaway 7", ModePermits: &yes}}}
	res := recorder(d).Record(s, func(s Sample, hv HistoryView) View { return View{Sample: s} })
	if !res.Recorded {
		t.Fatalf("not recorded: %s", res.Reason)
	}
	var raw []byte
	err := filepath.Walk(filepath.Join(d.Path, history.DirName), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			b, rerr := os.ReadFile(p)
			raw = append(raw, b...)
			return rerr
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"node-secret-name", "subprocess", "high_cpu", "runaway_candidate", "reason-text",
		"--runaway", "mode_permits", "runaways_mode", "exceeded"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("history carries display-only %q", leak)
		}
	}
	if s.Agents.Entries[0].Name != "node-secret-name" {
		t.Error("recording modified the caller's sample")
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Latest == nil || v.Latest.Sample.Agents == nil {
		t.Fatalf("agent view not read back: %+v", v)
	}
	e, ok := v.Latest.Sample.Agents.Entry("7:1")
	if !ok || !e.CPUCores.OK() || e.CPUCores.Num != 1.2 || e.Harness != "claude-code" {
		t.Errorf("recorded entry = %+v", e)
	}
}

// A recorded agent view with invalid values is rejected like any other
// invalid record.
func TestRecordAgentValuesValidated(t *testing.T) {
	bad := []*AgentView{
		{Avail: "bogus"},
		{Avail: Unavailable},
		{Avail: Avail, Entries: []AgentEntry{{Identity: AgentIdentity{PID: 0}, Harness: "x", RSS: Num(1), CPUCores: Num(1), OpenFiles: Num(1)}}},
		{Avail: Avail, Entries: []AgentEntry{{Identity: AgentIdentity{PID: 3}, Harness: "x", RSS: Num(-1), CPUCores: Num(1), OpenFiles: Num(1)}}},
		{Avail: Avail, Entries: []AgentEntry{{Identity: AgentIdentity{PID: 3}, Harness: "x", RSS: Num(1), CPUCores: Num(math.NaN()), OpenFiles: Num(1)}}},
	}
	for i, v := range bad {
		if validAgents(v) {
			t.Errorf("case %d accepted: %+v", i, v)
		}
	}
	if !validAgents(nil) || !validAgents(&AgentView{Avail: Unavailable, Reason: "time budget"}) {
		t.Error("valid views rejected")
	}
}
