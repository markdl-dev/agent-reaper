package hygiene

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func TestPreviewDerivationSkips(t *testing.T) {
	v := monitor.View{History: monitor.HistoryView{Available: true, Latest: &monitor.Record{}}}
	v.Derived.Skipped = 1
	r := Preview(policy.Default(), v)
	if !r.Incomplete || r.Stale || r.History != "incomplete" {
		t.Fatal(r)
	}
	v.Stale = true
	r = Preview(policy.Default(), v)
	if !r.Incomplete || !r.Stale || r.History != "stale" {
		t.Fatal(r)
	}
}

func TestPreviewCombinedHistoryDegradation(t *testing.T) {
	for _, history := range []monitor.HistoryView{
		{Available: true, Latest: &monitor.Record{}, Skipped: 1},
		{Available: true, Latest: &monitor.Record{}, Damaged: 1},
		{Available: true, Latest: &monitor.Record{}, InProgress: true},
	} {
		v := monitor.View{History: history, Stale: true}
		r := Preview(policy.Default(), v)
		data, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if r.History != "stale" || !r.Stale || !r.Incomplete ||
			!strings.Contains(string(data), `"history_stale":true`) ||
			!strings.Contains(string(data), `"history_incomplete":true`) ||
			!strings.Contains(r.String(), "History stale true  incomplete true") {
			t.Fatalf("combined degradation lost: %s", data)
		}
	}
}

func TestPreviewTrace(t *testing.T) {
	p := policy.Default()
	now := time.Now()
	s := monitor.Sample{Time: now, Boot: "test", Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(200), FreeShare: monitor.Num(.2)}}}
	f := &s.Filesystems[0]
	hv := monitor.HistoryView{}
	step := func(want string, suppressed bool) {
		t.Helper()
		s.Time = s.Time.Add(time.Minute)
		v := monitor.Evaluate(p, s, hv, time.Minute)
		r := Preview(p, v)
		if x := r.Filesystems[0].Free; x.Tier != want || x.Suppressed != suppressed {
			t.Fatalf("%+v", r)
		}
		hv = monitor.HistoryView{Available: true, Latest: &monitor.Record{State: v.State}}
	}
	step("ok", false)
	f.FreeShare = monitor.Num(.14)
	step("warning", false)
	f.FreeShare = monitor.Num(.16)
	step("warning", false)
	f.FreeShare = monitor.Num(.18)
	step("warning", false)
	step("ok", false)
	f.FreeShare = monitor.Num(.14)
	step("warning", true)
	f.FreeShare = monitor.Num(.04)
	step("critical", false)
	f.Available = monitor.Missing("denied")
	step("unknown", false)
	f.Available = monitor.Num(200)
	warn := int64(250)
	f.FreeBytesWarning = &warn
	f.FreeShare = monitor.Num(.2)
	s.Time = s.Time.Add(time.Hour)
	step("warning", false)
	hv.Samples = []monitor.Sample{{Time: s.Time.Add(-30 * time.Minute), Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(500)}}}}
	s.Time = s.Time.Add(time.Minute)
	r := Preview(p, monitor.Evaluate(p, s, hv, 0))
	if r.Filesystems[0].TimeToFull.Tier != "critical" {
		t.Fatal(r)
	}
}

func TestPreviewRestartAndRecovery(t *testing.T) {
	p := policy.Default()
	s := monitor.Sample{Time: time.Now().UTC().Truncate(time.Second), Boot: "fixture", Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(50), FreeShare: monitor.Num(.04)}}}
	var h monitor.HistoryView
	sample := func() Report {
		v := monitor.Evaluate(p, s, h, time.Minute)
		r := Preview(p, v)
		// Round-trip the F03 record as a new invocation would see it.
		data, err := json.Marshal(monitor.Record{State: v.State})
		if err != nil {
			t.Fatal(err)
		}
		var rec monitor.Record
		if err = json.Unmarshal(data, &rec); err != nil {
			t.Fatal(err)
		}
		h = monitor.HistoryView{Available: true, Latest: &rec}
		s.Time = s.Time.Add(time.Minute)
		return r
	}
	if r := sample(); r.History != "unavailable" || r.Filesystems[0].Free.Tier != "critical" {
		t.Fatal(r)
	}
	s.Filesystems[0].FreeShare = monitor.Num(.25)
	if r := sample(); r.Filesystems[0].Free.Tier != "critical" {
		t.Fatal("premature recovery", r)
	}
	if r := sample(); len(r.Filesystems[0].Free.Transitions) != 1 || r.Filesystems[0].Free.Transitions[0] != (Transition{Kind: "tier", From: "critical", To: "ok"}) {
		t.Fatal("missing recovery", r)
	}
	s.Time = s.Time.Add(time.Hour)
	if r := sample(); r.History != "stale" {
		t.Fatal(r)
	}
}

func TestPreviewSimultaneousTransitions(t *testing.T) {
	p := policy.Default()
	s := monitor.Sample{Time: time.Now(), Boot: "fixture", Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(20)}}}
	var h monitor.HistoryView
	var r Report
	for _, share := range []monitor.Value{monitor.Missing("offline"), monitor.Num(.3), monitor.Missing("offline"), monitor.Num(.02)} {
		s.Time = s.Time.Add(time.Minute)
		s.Filesystems[0].FreeShare = share
		v := monitor.Evaluate(p, s, h, time.Minute)
		r = Preview(p, v)
		h = monitor.HistoryView{Available: true, Latest: &monitor.Record{State: v.State}}
	}
	data, err := json.Marshal(r.Filesystems[0].Free)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Transitions []struct {
			Kind, From, To string
			Suppressed     *bool
		}
	}
	if err = json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	events := result.Transitions
	if len(events) != 2 || events[0].Kind != "availability" || events[0].From != "unreadable" || events[0].To != "readable" || events[0].Suppressed == nil || !*events[0].Suppressed ||
		events[1].Kind != "tier" || events[1].From != "ok" || events[1].To != "critical" || events[1].Suppressed == nil || *events[1].Suppressed {
		t.Fatal(string(data))
	}
	if !strings.Contains(r.String(), "(availability unreadable -> readable [suppressed]) (tier ok -> critical)") {
		t.Fatal(r.String())
	}
}

func TestPreviewSuppressedTierAcrossAvailability(t *testing.T) {
	p := policy.Default()
	var h monitor.HistoryView
	now := time.Now().UTC()
	for i, share := range []monitor.Value{monitor.Num(.1), monitor.Num(.3), monitor.Num(.3), monitor.Num(.1), monitor.Missing("offline"), monitor.Num(.1)} {
		s := monitor.Sample{Time: now.Add(time.Duration(i) * time.Minute), Boot: "fixture", Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(10), FreeShare: share}}}
		v := monitor.Evaluate(p, s, h, time.Minute)
		h.Available = true
		h.Latest = &monitor.Record{Sample: s, State: v.State}
		h.Samples = append(h.Samples, s)
		if i < 3 {
			continue
		}
		m := Preview(p, v).Filesystems[0].Free
		if !m.Suppressed || len(m.Transitions) != 1 || strings.Count(m.String(), "[suppressed]") != 1 {
			t.Fatalf("step %d: %+v text %q", i, m.Transitions, m.String())
		}
		if i > 3 && (m.Transitions[0].Kind != "availability" || m.Transitions[0].Suppressed) {
			t.Fatalf("expected only unsuppressed availability: %+v", m.Transitions)
		}
	}
}

// A tier step-down resets Since even when the replacement never entered
// warning. Exercise both the transition and subsequent recorded warnings.
func TestPreviewNeverVerifiesPressure(t *testing.T) {
	p := policy.Default()
	p.Monitor.Persistence = time.Minute
	start := time.Now().UTC()
	for _, tc := range []struct {
		name   string
		device uint64
		free   float64
		tiers  []string
	}{
		{"same volume", 1, 3, []string{"critical", "critical", "critical"}},
		{"healthy remount", 2, 60, []string{"critical", "ok", "ok"}},
		{"partial recovery", 2, 16, []string{"critical", "warning", "warning", "warning"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h monitor.HistoryView
			for i, want := range append([]string{"critical"}, tc.tiers...) {
				dev, free := tc.device, tc.free
				if i == 0 {
					dev, free = 1, 3
				}
				s := monitor.Sample{Time: start.Add(time.Duration(i) * time.Minute), Boot: "fixture",
					Filesystems: []monitor.Filesystem{{Key: "~", Device: dev, Available: monitor.Num(free), FreeShare: monitor.Num(free / 100)}}}
				v := monitor.Evaluate(p, s, h, time.Minute)
				r := Preview(p, v)
				f := r.Filesystems[0]
				if f.Free.Tier != want || f.Available == nil || *f.Available != free {
					t.Fatal(r)
				}
				if i == 2 && want == "warning" && (len(f.Free.Transitions) != 1 || f.Free.Transitions[0].From != "critical" || f.Free.Transitions[0].To != "warning") {
					t.Fatal("lost provisional downgrade", r)
				}
				checkProvisional(t, r, i == 0)
				h.Available = true
				h.Latest = &monitor.Record{Sample: s, State: v.State}
				h.Samples = append(h.Samples, s)
				h.Events = append(h.Events, v.Transitions...)
			}
		})
	}
}

func checkProvisional(t *testing.T, r Report, missing bool) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Tiers       string           `json:"f03_tiers"`
		Persistence string           `json:"persistence_evaluation"`
		Lineage     string           `json:"device_lineage"`
		Reason      string           `json:"reason"`
		History     string           `json:"sample_history"`
		Filesystems []map[string]any `json:"filesystems"`
	}
	if err = json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	wantHistory := "current"
	if missing {
		wantHistory = "unavailable"
	}
	if doc.History != wantHistory || doc.Tiers != "provisional" || doc.Persistence != "unavailable" || doc.Lineage != "unavailable" ||
		!strings.Contains(doc.Reason, "previous volumes") || !strings.Contains(doc.Reason, "increment C") {
		t.Errorf("unexpected assurance fields: %s", data)
	}
	for _, f := range doc.Filesystems {
		if _, exists := f["history"]; exists {
			t.Error("volume history verdict exposed")
		}
	}
	text := r.String()
	if strings.Contains(string(data), "sustained") || strings.Contains(text, "sustained") ||
		!strings.Contains(text, "PROVISIONAL") || !strings.Contains(text, "persistence evaluation unavailable") ||
		!strings.Contains(text, "device lineage unavailable") || !strings.Contains(text, doc.Reason) {
		t.Errorf("unexpected assurance: %s", text)
	}
}
