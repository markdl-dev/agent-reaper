package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func i64(v int64) *int64 { return &v }

func gtargets(labels ...string) []GrowthTarget {
	var out []GrowthTarget
	for _, l := range labels {
		out = append(out, GrowthTarget{Label: l, Path: "/fixture/" + l, AlertSize: 5 << 30, Def: GrowthDef("/fixture/"+l, "")})
	}
	return out
}

// fakeMeasure records the order of measurements and can block.
type fakeMeasure struct {
	mu      sync.Mutex
	order   []string
	block   chan struct{}
	started chan string
}

func (f *fakeMeasure) measure(ctx context.Context, root, pattern string) GrowthResult {
	f.mu.Lock()
	f.order = append(f.order, root)
	f.mu.Unlock()
	if f.started != nil {
		f.started <- root
	}
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return GrowthResult{Status: GrowthTimeout}
		}
	}
	return GrowthResult{Size: 1 << 20}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Targets become due by growth_interval and are measured oldest first, one
// at a time (FR-032).
func TestGrowthDueOldestFirst(t *testing.T) {
	now := fixedNow
	ts := gtargets("a", "b", "c", "d")
	last := map[string]time.Time{
		ts[0].Key(): now.Add(-2 * time.Hour),    // due (interval 1h), older
		ts[1].Key(): now.Add(-30 * time.Minute), // not due
		ts[2].Key(): now.Add(-90 * time.Minute), // due, newer
		// d never measured: due first
	}
	g := &GrowthRunner{Targets: ts, Interval: time.Hour, Timeout: time.Minute}
	order, wait := g.due(now, last)
	var got []string
	for _, t := range order {
		got = append(got, t.Label)
	}
	if strings.Join(got, ",") != "d,a,c" {
		t.Fatalf("due order = %v", got)
	}
	if wait != 0 {
		t.Fatalf("wait = %s with due targets", wait)
	}
	last[ts[3].Key()], last[ts[0].Key()], last[ts[2].Key()] = now, now, now
	if order, wait = g.due(now, last); len(order) != 0 || wait != 30*time.Minute {
		t.Fatalf("nothing due: order=%v wait=%s (b is due in 30m)", order, wait)
	}
	// A redefined target (new def) is due at once.
	g.Targets[1].Def = GrowthDef("/elsewhere", "")
	if order, _ = g.due(now, last); len(order) != 1 || order[0].Label != "b" {
		t.Fatalf("redefined target not due: %v", order)
	}
}

// Measurement runs in its own goroutine: Take never waits for it, and only
// one target is measured at a time.
func TestGrowthRunnerNeverBlocksSampling(t *testing.T) {
	f := &fakeMeasure{block: make(chan struct{}), started: make(chan string, 4)}
	g := &GrowthRunner{Targets: gtargets("a", "b"), Interval: time.Hour, Timeout: time.Minute, Measure: f.measure, Now: func() time.Time { return fixedNow }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := g.Start(ctx, nil)
	<-f.started
	start := time.Now()
	if recs := g.Take(); len(recs) != 0 {
		t.Fatalf("records before any measurement finished: %+v", recs)
	}
	if time.Since(start) > 100*time.Millisecond {
		t.Fatal("Take waited for a measurement")
	}
	select {
	case r := <-f.started:
		t.Fatalf("second measurement %s started while the first runs", r)
	case <-time.After(50 * time.Millisecond):
	}
	close(f.block)
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.order) == 2
	})
	var recs []GrowthRecord
	waitFor(t, func() bool { recs = append(recs, g.Take()...); return len(recs) == 2 })
	for _, r := range recs {
		if r.V != 1 || r.Type != "growth" || r.Size == nil || *r.Size != 1<<20 || r.Def == "" || r.Status != "" {
			t.Fatalf("record = %+v", r)
		}
	}
	cancel()
	<-done
}

// A measurement in progress when watch stops is abandoned, not recorded.
func TestGrowthAbandonedAtStop(t *testing.T) {
	f := &fakeMeasure{block: make(chan struct{}), started: make(chan string, 4)}
	g := &GrowthRunner{Targets: gtargets("a"), Interval: time.Hour, Timeout: time.Minute, Measure: f.measure, Now: func() time.Time { return fixedNow }}
	ctx, cancel := context.WithCancel(context.Background())
	done := g.Start(ctx, nil)
	<-f.started
	cancel()
	<-done
	if recs := g.Take(); len(recs) != 0 {
		t.Fatalf("abandoned measurement recorded: %+v", recs)
	}
}

// The target's own time limit gives a timeout record.
func TestGrowthTimeoutRecorded(t *testing.T) {
	f := &fakeMeasure{block: make(chan struct{})}
	g := &GrowthRunner{Targets: gtargets("a"), Interval: time.Hour, Timeout: 20 * time.Millisecond, Measure: f.measure, Now: func() time.Time { return fixedNow }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.Start(ctx, nil)
	var recs []GrowthRecord
	waitFor(t, func() bool { recs = append(recs, g.Take()...); return len(recs) == 1 })
	if recs[0].Status != GrowthTimeout || recs[0].Size != nil {
		t.Fatalf("record = %+v", recs[0])
	}
}

// Requeued records (sample not recorded) come back on the next Take.
func TestGrowthRequeue(t *testing.T) {
	g := &GrowthRunner{}
	r := GrowthRecord{V: 1, Type: "growth", Label: "a"}
	g.Requeue([]GrowthRecord{r})
	if got := g.Take(); len(got) != 1 || got[0].Label != "a" {
		t.Fatalf("requeued = %+v", got)
	}
	if got := g.Take(); len(got) != 0 {
		t.Fatalf("taken twice: %+v", got)
	}
}

// The scheduler starts from the last recorded measurement times.
func TestGrowthLastFromHistory(t *testing.T) {
	ts := gtargets("a")
	recs := []GrowthRecord{
		{V: 1, Type: "growth", Time: fixedNow.Add(-5 * time.Hour), Label: "a", Def: ts[0].Def, Size: i64(1)},
		{V: 1, Type: "growth", Time: fixedNow.Add(-1 * time.Hour), Label: "a", Def: ts[0].Def, Status: GrowthDenied},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0000000000000000", Size: i64(1)}, // other definition
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Subdir: "x", Def: ts[0].Def, Size: i64(1)},
	}
	last := LastMeasured(recs)
	if got := last[ts[0].Key()]; !got.Equal(fixedNow.Add(-time.Hour)) {
		t.Fatalf("last = %v", got)
	}
}

func grec(label, subdir string, age time.Duration, size int64) GrowthRecord {
	return GrowthRecord{V: 1, Type: "growth", Time: fixedNow.Add(-age), Label: label, Subdir: subdir, Def: GrowthDef("/fixture/"+label, ""), Size: i64(size)}
}

// Baseline: the newest measurement at least 24 h old, else the oldest at
// least 3 h old, else insufficient history (FR-032).
func TestGrowthBaseline(t *testing.T) {
	cur := grec("a", "", 0, 100)
	cases := []struct {
		name string
		hist []GrowthRecord
		want int64 // baseline size, -1 = insufficient
	}{
		{"none", nil, -1},
		{"too young", []GrowthRecord{grec("a", "", 2*time.Hour, 10)}, -1},
		{"oldest over 3h", []GrowthRecord{grec("a", "", 4*time.Hour, 10), grec("a", "", 5*time.Hour, 20), grec("a", "", time.Hour, 30)}, 20},
		{"newest over 24h", []GrowthRecord{grec("a", "", 48*time.Hour, 5), grec("a", "", 25*time.Hour, 7), grec("a", "", 4*time.Hour, 9)}, 7},
		{"other subdir ignored", []GrowthRecord{grec("a", "x", 30*time.Hour, 1)}, -1},
		{"failed measurement ignored", []GrowthRecord{{V: 1, Type: "growth", Time: fixedNow.Add(-30 * time.Hour), Label: "a", Def: cur.Def, Status: GrowthTimeout}}, -1},
	}
	for _, c := range cases {
		b, ok := GrowthBaseline(cur, c.hist)
		switch {
		case c.want < 0 && ok:
			t.Errorf("%s: baseline %+v, want insufficient", c.name, b)
		case c.want >= 0 && (!ok || *b.Size != c.want):
			t.Errorf("%s: baseline %+v ok=%v, want size %d", c.name, b, ok, c.want)
		}
	}
	// A changed path or pattern (def) starts a fresh baseline.
	old := grec("a", "", 30*time.Hour, 1)
	old.Def = GrowthDef("/fixture/a", "*")
	if _, ok := GrowthBaseline(cur, []GrowthRecord{old}); ok {
		t.Fatal("baseline from another definition")
	}
}

// The view lists totals, the largest growers, and warning observations at
// the alert size.
func TestGrowthViewAndObservations(t *testing.T) {
	ts := gtargets("caches", "idle")
	ts[0].Pattern = "*"
	ts[0].Def = GrowthDef(ts[0].Path, "*")
	ts[0].AlertSize = 1 << 30
	def := ts[0].Def
	rec := func(subdir string, age time.Duration, size int64) GrowthRecord {
		return GrowthRecord{V: 1, Type: "growth", Time: fixedNow.Add(-age), Label: "caches", Subdir: subdir, Def: def, Size: i64(size)}
	}
	hist := []GrowthRecord{
		rec("", 26*time.Hour, 10<<30), rec("a", 26*time.Hour, 1<<30), rec("b", 26*time.Hour, 1<<30), rec("c", 26*time.Hour, 1<<30), rec("d", 26*time.Hour, 1<<30),
		rec("", time.Hour, 13<<30), rec("a", time.Hour, 3<<30), rec("b", time.Hour, 1<<30+1<<20), rec("c", time.Hour, 2<<30), rec("d", time.Hour, 1<<30+5<<20),
		rec("new", time.Hour, 1<<30), // no baseline
	}
	views := BuildGrowthView(ts, hist, 3)
	if len(views) != 2 {
		t.Fatalf("views = %+v", views)
	}
	v := views[0]
	if v.Label != "caches" || !v.Total.Size.OK() || v.Total.Size.Num != 13<<30 || !v.Total.Delta.OK() || v.Total.Delta.Num != 3<<30 ||
		v.Total.BaselineAge != 25*3600 || !v.Total.Measured.Equal(fixedNow.Add(-time.Hour)) {
		t.Fatalf("total = %+v", v.Total)
	}
	var growers []string
	for _, g := range v.Growers {
		growers = append(growers, g.Subdir)
	}
	if strings.Join(growers, ",") != "a,c,d" {
		t.Fatalf("growers = %v", growers)
	}
	if views[1].Label != "idle" || views[1].Total.Size.Avail != Unavailable || !strings.Contains(views[1].Total.Size.Reason, "not measured yet") {
		t.Fatalf("unmeasured target = %+v", views[1].Total)
	}
	obs := GrowthObservations(views, 0.1, nil)
	got := map[string]alert.Observation{}
	for _, o := range obs {
		got[o.Subject] = o
	}
	if o := got["growth:caches"]; !o.Readable || !o.Cond.Warn || o.Cond.Crit || o.Host {
		t.Fatalf("total observation = %+v", o)
	}
	if o := got["growth:caches/a"]; !o.Cond.Warn {
		t.Fatalf("a grew 2 GiB over a 1 GiB alert size: %+v", o)
	}
	if _, ok := got["growth:caches/b"]; ok {
		t.Fatal("b grew 1 MiB, clear of the alert size, and is not in a warning tier: not observed")
	}
	// Already in a warning tier, b is observed so that it can recover.
	held := map[string]alert.SubjectState{"growth:caches/b": {Tier: alert.Warning, Readable: true}}
	var bObs *alert.Observation
	for _, o := range GrowthObservations(views, 0.1, held) {
		if o.Subject == "growth:caches/b" {
			bObs = &o
		}
	}
	if bObs == nil || bObs.Cond.Warn || !bObs.Cond.WarnClear {
		t.Fatalf("held b = %+v", bObs)
	}
	if _, ok := got["growth:caches/new"]; ok {
		t.Fatal("a subdirectory without a baseline is observed")
	}
	if _, ok := got["growth:idle"]; ok {
		t.Fatal("an unmeasured target is observed")
	}
}

// A failed latest measurement is an unreadable (non-host) observation.
func TestGrowthFailedMeasurementUnreadable(t *testing.T) {
	ts := gtargets("a")
	hist := []GrowthRecord{grec("a", "", 30*time.Hour, 1),
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: ts[0].Def, Status: GrowthDenied}}
	views := BuildGrowthView(ts, hist, 3)
	if views[0].Total.Status != GrowthDenied || views[0].Total.Size.OK() {
		t.Fatalf("view = %+v", views[0].Total)
	}
	obs := GrowthObservations(views, 0.1, nil)
	if len(obs) != 1 || obs[0].Readable || obs[0].Host || obs[0].Reason != "measurement denied" {
		t.Fatalf("obs = %+v", obs)
	}
}

// GrowthTargets derives display labels (redacted and sanitized) and the
// definition hash from policy.
func TestGrowthTargetsFromPolicy(t *testing.T) {
	p := policy.Default()
	p.Monitor.Growth = []policy.GrowthTarget{{Label: "c", Path: "/x", Pattern: "*", AlertSize: 7}, {Label: "d", Path: "/x", AlertSize: 7}}
	ts := GrowthTargets(p)
	if len(ts) != 2 || ts[0].Def == ts[1].Def || ts[0].Def != GrowthDef("/x", "*") || len(ts[0].Def) != 16 {
		t.Fatalf("targets = %+v", ts)
	}
}

// Subdirectory names are redacted and sanitized before they are recorded
// (SC-008, FR-044).
func TestGrowthRecordsSanitized(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	res := GrowthResult{Size: 3, Subdirs: []SubdirSize{{Name: "build-" + secret, Size: 1}, {Name: "esc\x1b[31mred", Size: 2}}}
	recs := growthRecords(GrowthTarget{Label: "t", Def: "0123456789abcdef"}, fixedNow, time.Second, res)
	b, _ := json.Marshal(recs)
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "\x1b") || strings.Contains(string(b), `\u001b`) {
		t.Fatalf("unsanitized records: %s", b)
	}
	if len(recs) != 3 || recs[0].Subdir != "" || *recs[0].Size != 3 || recs[0].Duration != 1 {
		t.Fatalf("records = %+v", recs)
	}
}

// T047 history: growth records are appended in the same recording step as
// the sample, under the lock, and read back as the growth series.
func TestRecorderAppendsGrowthWithSample(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	g := grec("a", "", 0, 42)
	g.Time = at(0).Time
	res := r.RecordWithGrowth(at(0), []GrowthRecord{g}, fixed(nil))
	if !res.Recorded || res.GrowthRecorded != 1 {
		t.Fatalf("result = %+v", res)
	}
	st, err := history.Open(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lines, _ := st.Read(history.SeriesGrowth, fixedNow.Add(-time.Hour))
	if len(lines.Lines) != 1 || !strings.Contains(string(lines.Lines[0]), `"type":"growth"`) || !strings.Contains(string(lines.Lines[0]), `"size":42`) {
		t.Fatalf("growth lines = %q", lines.Lines)
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if len(v.Growth) != 1 || *v.Growth[0].Size != 42 {
		t.Fatalf("history growth = %+v", v.Growth)
	}
	// A busy lock records neither.
	lock, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	res = r.RecordWithGrowth(at(1), []GrowthRecord{g}, fixed(nil))
	lock.Release()
	if res.Recorded || res.GrowthRecorded != 0 {
		t.Fatalf("busy lock recorded: %+v", res)
	}
}

// Invalid growth lines are invalid history: recording stops (as for samples).
func TestInvalidGrowthRecordSkipped(t *testing.T) {
	for _, bad := range []GrowthRecord{
		{V: 2, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef", Size: i64(1)},
		{V: 1, Type: "growth", Label: "a", Def: "0123456789abcdef", Size: i64(1)},
		{V: 1, Type: "growth", Time: fixedNow, Def: "0123456789abcdef", Size: i64(1)},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "xyz", Size: i64(1)},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef"},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef", Size: i64(-1)},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef", Size: i64(1), Status: GrowthDenied},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef", Status: "weird"},
		{V: 1, Type: "growth", Time: fixedNow, Label: "a", Def: "0123456789abcdef", Size: i64(1), Duration: -1},
	} {
		if validGrowth(bad, fixedNow.Add(time.Hour)) {
			t.Errorf("accepted %+v", bad)
		}
	}
	if !validGrowth(grec("a", "x", 0, 0), fixedNow) {
		t.Error("rejected a valid record")
	}
	if validGrowth(grec("a", "", -time.Hour, 1), fixedNow) {
		t.Error("accepted a future-dated record")
	}
}

// A walk blocked in the kernel ignores its context: the runner still records
// timeout at the target's limit, moves on to the next target, and does not
// start a second walk of the target while the first has not returned
// (FR-032).
func TestGrowthBlockedMeasureTimesOut(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	calls := map[string]int{}
	measure := func(ctx context.Context, root, pattern string) GrowthResult {
		mu.Lock()
		calls[root]++
		mu.Unlock()
		if root == "/fixture/stuck" {
			<-release // never looks at ctx
		}
		return GrowthResult{Size: 1 << 20}
	}
	// A short real interval: both targets come due again while the first
	// walk of "stuck" is still blocked.
	g := &GrowthRunner{Targets: gtargets("stuck", "ok"), Interval: 30 * time.Millisecond, Timeout: 20 * time.Millisecond, Measure: measure}
	ctx, cancel := context.WithCancel(context.Background())
	done := g.Start(ctx, nil)
	// Release the blocked walk before waiting for the runner, so a runner that
	// waits on the walk fails this test instead of hanging it.
	defer func() { cancel(); close(release); <-done }()
	var recs []GrowthRecord
	stuckRecs, okRecs := 0, 0
	waitFor(t, func() bool {
		for _, r := range g.Take() {
			recs = append(recs, r)
			switch {
			case r.Label == "stuck" && r.Status == GrowthTimeout && r.Size == nil:
				stuckRecs++
			case r.Label == "ok" && r.Size != nil:
				okRecs++
			default:
				t.Errorf("unexpected record %+v", r)
			}
		}
		return stuckRecs >= 2 && okRecs >= 2
	})
	if recs[0].Label != "stuck" {
		t.Fatalf("first record = %+v", recs[0])
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["/fixture/stuck"] != 1 {
		t.Fatalf("a second walk of a blocked target started: calls = %v", calls)
	}
}

// Labels that redact alike stay distinct subjects, stably (FR-044).
func TestGrowthRedactedLabelsDistinct(t *testing.T) {
	a, b := strings.Repeat("a1", 20), strings.Repeat("b2", 20)
	p := policy.Default()
	p.Monitor.Growth = []policy.GrowthTarget{{Label: a, Path: "/x", AlertSize: 7}, {Label: b, Path: "/y", AlertSize: 7}, {Label: "plain", Path: "/z", AlertSize: 7}}
	ts := GrowthTargets(p)
	if ts[0].Label == ts[1].Label || strings.Contains(ts[0].Label+ts[1].Label, a) || strings.Contains(ts[0].Label+ts[1].Label, b) {
		t.Fatalf("labels = %q, %q", ts[0].Label, ts[1].Label)
	}
	if ts[2].Label != "plain" {
		t.Fatalf("plain label = %q", ts[2].Label)
	}
	// Reordering the policy keeps each target's identity.
	p.Monitor.Growth[0], p.Monitor.Growth[1] = p.Monitor.Growth[1], p.Monitor.Growth[0]
	again := GrowthTargets(p)
	if again[1].Label != ts[0].Label || again[0].Label != ts[1].Label {
		t.Fatalf("labels moved: %q,%q then %q,%q", ts[0].Label, ts[1].Label, again[0].Label, again[1].Label)
	}
}

// Subdirectories whose names sanitize alike are one subject whose size is
// their sum, so the identity does not depend on which of them exist.
func TestGrowthSanitizedSubdirsMerged(t *testing.T) {
	s1, s2 := "ghp_"+strings.Repeat("A1b2C3d4", 5), "ghp_"+strings.Repeat("E5f6G7h8", 5)
	tg := GrowthTarget{Label: "t", Def: "0123456789abcdef"}
	both := growthRecords(tg, fixedNow, time.Second, GrowthResult{Size: 10, Subdirs: []SubdirSize{{Name: "b-" + s1, Size: 2}, {Name: "b-" + s2, Size: 3}, {Name: "plain", Size: 4}}})
	one := growthRecords(tg, fixedNow, time.Second, GrowthResult{Size: 10, Subdirs: []SubdirSize{{Name: "b-" + s2, Size: 3}, {Name: "plain", Size: 4}}})
	if len(both) != 3 || len(one) != 3 {
		t.Fatalf("records = %+v / %+v", both, one)
	}
	if both[1].Subdir != one[1].Subdir || *both[1].Size != 5 || *one[1].Size != 3 || both[2].Subdir != "plain" {
		t.Fatalf("merged = %q %d, alone = %q %d", both[1].Subdir, *both[1].Size, one[1].Subdir, *one[1].Size)
	}
}

// Subdirectory subjects are bounded per target so the alert state stays
// within a history line however many subdirectories match: only
// subdirectories at or near the alert size, or already in a warning tier,
// are observed, at most growthSubdirSubjects of them (FR-024).
func TestGrowthSubdirSubjectsBounded(t *testing.T) {
	ts := gtargets("caches")
	ts[0].Pattern, ts[0].AlertSize = "*", 1<<20
	ts[0].Def = GrowthDef(ts[0].Path, "*")
	rec := func(subdir string, age time.Duration, size int64) GrowthRecord {
		return GrowthRecord{V: 1, Type: "growth", Time: fixedNow.Add(-age), Label: "caches", Subdir: subdir, Def: ts[0].Def, Size: i64(size)}
	}
	hist := []GrowthRecord{rec("", 26*time.Hour, 0), rec("", time.Hour, 1)}
	for i := range 6000 {
		name := fmt.Sprintf("d%05d", i)
		grow := int64(2 << 20) // over the alert size
		if i%2 == 1 {
			grow = 1 // well below
		}
		hist = append(hist, rec(name, 26*time.Hour, 0), rec(name, time.Hour, grow))
	}
	views := BuildGrowthView(ts, hist, 3)
	prev := map[string]alert.SubjectState{"growth:caches/d00001": {Tier: alert.Warning, Readable: true}}
	obs := GrowthObservations(views, 0.1, prev)
	got := map[string]bool{}
	for _, o := range obs {
		got[o.Subject] = true
	}
	if len(obs) > growthSubdirSubjects+1 {
		t.Fatalf("%d observations for one target", len(obs))
	}
	if !got["growth:caches"] || !got["growth:caches/d00001"] {
		t.Fatalf("total or the warning subdirectory not observed: %v", len(got))
	}
	if got["growth:caches/d00003"] {
		t.Fatal("a quiet subdirectory is observed")
	}
	st, _ := alert.Evaluate(alert.Params{ClearSamples: 1}, alert.State{}, obs, alert.Clock{Now: fixedNow})
	b, err := json.Marshal(st)
	if err != nil || len(b) >= history.MaxLine/8 {
		t.Fatalf("state is %d bytes (%v)", len(b), err)
	}
}

// A sample too large for a history line is refused before any growth line is
// written, so its measurements are not recorded and stay pending (FR-032).
func TestRecorderOversizedSampleWritesNoGrowth(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	g := grec("a", "", 0, 42)
	g.Time = at(0).Time
	var obs []alert.Observation
	for i := range 20000 {
		obs = append(obs, alert.Observation{Subject: fmt.Sprintf("growth:a/%0100d", i), Readable: true, Cond: alert.Conditions{WarnClear: true, CritClear: true}})
	}
	res := r.RecordWithGrowth(at(0), []GrowthRecord{g}, fixed(obs))
	if res.Recorded || res.GrowthRecorded != 0 {
		t.Fatalf("result = %+v", res)
	}
	st, err := history.Open(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lines, _ := st.Read(history.SeriesGrowth, fixedNow.Add(-time.Hour))
	if len(lines.Lines) != 0 {
		t.Fatalf("growth written for a refused sample: %d lines", len(lines.Lines))
	}
}

// A warning subdirectory missing from the latest successful measurement
// recovers through clear_samples instead of vanishing; when the target's
// latest measurement failed it is unreadable and keeps its tier (FR-021).
func TestGrowthVanishedSubdirCarried(t *testing.T) {
	ts := gtargets("caches")
	ts[0].Pattern, ts[0].AlertSize = "*", 1<<20
	ts[0].Def = GrowthDef(ts[0].Path, "*")
	rec := func(subdir string, age time.Duration, size int64) GrowthRecord {
		return GrowthRecord{V: 1, Type: "growth", Time: fixedNow.Add(-age), Label: "caches", Subdir: subdir, Def: ts[0].Def, Size: i64(size)}
	}
	prev := map[string]alert.SubjectState{
		"growth:caches/gone":  {Tier: alert.Warning, Readable: true},
		"growth:caches/quiet": {Tier: alert.OK, Readable: true},
		"growth:other/x":      {Tier: alert.Warning, Readable: true},
	}
	hist := []GrowthRecord{rec("", 26*time.Hour, 0), rec("gone", 26*time.Hour, 0), rec("", time.Hour, 1)}
	find := func(obs []alert.Observation, subject string) *alert.Observation {
		for i := range obs {
			if obs[i].Subject == subject {
				return &obs[i]
			}
		}
		return nil
	}
	obs := GrowthObservations(BuildGrowthView(ts, hist, 3), 0.1, prev)
	o := find(obs, "growth:caches/gone")
	if o == nil || !o.Readable || !o.Cond.WarnClear || !o.Cond.CritClear || o.Cond.Warn {
		t.Fatalf("vanished warning subdirectory = %+v", o)
	}
	if find(obs, "growth:caches/quiet") != nil || find(obs, "growth:other/x") != nil {
		t.Fatal("an ok subject or another target's subject is carried")
	}
	failed := append(hist, GrowthRecord{V: 1, Type: "growth", Time: fixedNow, Label: "caches", Def: ts[0].Def, Status: GrowthDenied})
	obs = GrowthObservations(BuildGrowthView(ts, failed, 3), 0.1, prev)
	if o := find(obs, "growth:caches/gone"); o == nil || o.Readable || o.Reason != "measurement denied" {
		t.Fatalf("subdirectory of a failed measurement = %+v", o)
	}
}

// A walk that returns only after its deadline is a timeout, never a size,
// however the result and the deadline race (FR-032).
func TestGrowthResultAfterDeadlineIsTimeout(t *testing.T) {
	for i := range 30 {
		measure := func(ctx context.Context, root, pattern string) GrowthResult {
			<-ctx.Done() // the last call unblocks just as the limit passes
			return GrowthResult{Size: 1 << 20}
		}
		g := &GrowthRunner{Timeout: 5 * time.Millisecond}
		res, _ := g.measureOne(context.Background(), measure, gtargets("a")[0], map[string]chan struct{}{})
		if res.Status != GrowthTimeout || res.Size != 0 {
			t.Fatalf("iteration %d: result after the deadline = %+v", i, res)
		}
	}
}

// Baselines are looked up per subject, not by rescanning all history for
// every subdirectory: thousands of subdirectories and many retained
// measurements still build the view quickly (FR-038).
func TestGrowthViewScalesWithSubdirectories(t *testing.T) {
	ts := gtargets("caches")
	ts[0].Pattern = "*"
	ts[0].Def = GrowthDef(ts[0].Path, "*")
	var hist []GrowthRecord
	const subdirs, measurements = 6000, 56
	for m := range measurements {
		at := fixedNow.Add(-time.Duration(measurements-1-m) * 6 * time.Hour)
		hist = append(hist, GrowthRecord{V: 1, Type: "growth", Time: at, Label: "caches", Def: ts[0].Def, Size: i64(int64(m))})
		for i := range subdirs {
			hist = append(hist, GrowthRecord{V: 1, Type: "growth", Time: at, Label: "caches", Subdir: fmt.Sprintf("d%05d", i), Def: ts[0].Def, Size: i64(int64(m * i))})
		}
	}
	start := time.Now()
	views := BuildGrowthView(ts, hist, 3)
	took := time.Since(start)
	if len(views[0].Subdirs) != subdirs {
		t.Fatalf("subdirs = %d", len(views[0].Subdirs))
	}
	// The newest measurement at least 24 h older is 4 measurements back.
	e := views[0].Subdirs[7]
	if e.Subdir != "d00007" || !e.Delta.OK() || e.Delta.Num != 4*7 || e.BaselineAge != 24*3600 {
		t.Fatalf("entry = %+v", e)
	}
	if took > 3*time.Second {
		t.Fatalf("building the view took %s", took)
	}
}

// An unterminated tail in the newest growth segment (a write in progress)
// is reported as history in progress, like the sample series (FR-024).
func TestGrowthHistoryInProgress(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	g := grec("a", "", 0, 42)
	g.Time = at(0).Time
	if res := r.RecordWithGrowth(at(0), []GrowthRecord{g}, fixed(nil)); !res.Recorded {
		t.Fatalf("result = %+v", res)
	}
	if v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour)); v.InProgress {
		t.Fatal("complete history reported in progress")
	}
	seg := filepath.Join(d.Path, history.DirName, "g-"+fixedNow.UTC().Format("20060102")+"-0001.jsonl")
	f, err := os.OpenFile(seg, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"v":1,"type":"gro`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if !v.InProgress || len(v.Growth) != 1 {
		t.Fatalf("in progress = %v, growth = %d", v.InProgress, len(v.Growth))
	}
}

// Stale alert state (FR-023) does not steer growth observations: its
// retained subjects neither get carried nor displace fresh warnings under the
// per-target bound.
func TestGrowthIgnoresStaleState(t *testing.T) {
	pol := policy.Default()
	pol.Monitor.Growth = []policy.GrowthTarget{{Label: "caches", Path: "/fixture/caches", Pattern: "*", AlertSize: 1 << 20}}
	def := GrowthDef("/fixture/caches", "*")
	s := healthy()
	rec := func(subdir string, age time.Duration, size int64) GrowthRecord {
		return GrowthRecord{V: 1, Type: "growth", Time: s.Time.Add(-age), Label: "caches", Subdir: subdir, Def: def, Size: i64(size)}
	}
	hv := agentState(alert.OK, s.Time.Add(-24*time.Hour)) // stale: a day old
	hv.Growth = []GrowthRecord{rec("", 26*time.Hour, 0), rec("", time.Hour, 1)}
	for i := range 40 {
		name := fmt.Sprintf("fresh%02d", i)
		hv.Growth = append(hv.Growth, rec(name, 26*time.Hour, 0), rec(name, time.Hour, 2<<20))
	}
	for i := range 32 {
		hv.Latest.State.Subjects[fmt.Sprintf("growth:caches/stale%02d", i)] = alert.SubjectState{Tier: alert.Warning, Readable: true}
	}
	v := Evaluate(pol, s, hv, time.Minute)
	fresh := 0
	for _, o := range v.Observations {
		if strings.HasPrefix(o.Subject, "growth:caches/stale") {
			t.Fatalf("observation derived from stale state: %+v", o)
		}
		if strings.HasPrefix(o.Subject, "growth:caches/fresh") {
			fresh++
		}
	}
	if fresh != growthSubdirSubjects {
		t.Fatalf("fresh subdirectory observations = %d, want %d", fresh, growthSubdirSubjects)
	}
}
