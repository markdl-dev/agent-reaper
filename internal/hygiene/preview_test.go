package hygiene

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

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

func TestSustainedPressure(t *testing.T) {
	p := policy.Default()
	now := time.Now()
	var h monitor.HistoryView
	var s monitor.Sample
	for i := 0; i <= 16; i++ {
		s = monitor.Sample{Time: now.Add(time.Duration(i) * time.Minute), Boot: "test", Filesystems: []monitor.Filesystem{{Key: "~", Device: 4, Available: monitor.Num(100), FreeShare: monitor.Num(.1)}}}
		v := monitor.Evaluate(p, s, h, time.Minute)
		if i == 16 {
			break
		}
		h.Available = true
		h.Samples = append(h.Samples, s)
		h.Events = append(h.Events, v.Transitions...)
		h.Latest = &monitor.Record{State: v.State, Sample: s}
	}
	check := func(want bool) {
		t.Helper()
		v := monitor.Evaluate(p, s, h, 0)
		if got := Preview(p, v).Filesystems[0].Free.Sustained; got != want {
			t.Fatalf("sustained %v want %v", got, want)
		}
	}
	check(true)
	h.Skipped++
	check(false)
	h.Skipped = 0
	h.Samples[5].Filesystems[0].Device++
	check(false)
	h.Samples[5].Filesystems[0].Device--
	h.Samples[7].Filesystems[0].Available = monitor.Missing("denied")
	check(false)
	h.Samples[7].Filesystems[0].Available = monitor.Num(100)
	h.Samples = append(h.Samples[:3], h.Samples[12:]...)
	check(false)
	s.Boot = "restart"
	check(false)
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

func TestPreviewDeviceEvidence(t *testing.T) {
	p := policy.Default()
	p.Monitor.Persistence = time.Minute
	prior := monitor.Sample{Time: time.Now(), Boot: "test", Filesystems: []monitor.Filesystem{
		{Key: "home", Device: 1, Available: monitor.Num(3), FreeShare: monitor.Num(.03)},
		{Key: "other", Device: 2, Available: monitor.Num(3), FreeShare: monitor.Num(.03)},
	}}
	state := monitor.Evaluate(p, prior, monitor.HistoryView{}, time.Minute).State
	for _, tc := range []struct {
		name   string
		device uint64
		share  float64
		reason string
	}{
		{"healthy replacement", 3, .5, "device changed"},
		{"critical replacement", 3, .03, "device changed"},
		{"unknown current device", 0, .03, "device unavailable"},
		{"unknown previous device", 1, .03, "device unavailable"},
		{"missing previous sample", 1, .03, "missing filesystem"},
		{"unreadable sample", 1, .03, "reading unavailable"},
		{"unreadable previous sample", 1, .03, "reading unavailable"},
		{"duplicate previous key", 1, .03, "ambiguous filesystem"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := prior
			old.Filesystems = append([]monitor.Filesystem(nil), prior.Filesystems...)
			current := monitor.Sample{Time: prior.Time.Add(time.Minute), Boot: prior.Boot, Filesystems: []monitor.Filesystem{
				{Key: "home", Device: tc.device, Available: monitor.Num(tc.share * 100), FreeShare: monitor.Num(tc.share)}, prior.Filesystems[1]}}
			switch tc.name {
			case "duplicate previous key":
				old.Filesystems = append(old.Filesystems, old.Filesystems[0])
			case "unreadable previous sample":
				old.Filesystems[0].FreeShare = monitor.Missing("offline")
			case "unknown previous device":
				old.Filesystems[0].Device = 0
			case "missing previous sample":
				old.Filesystems = old.Filesystems[1:]
			case "unreadable sample":
				current.Filesystems[0].Available = monitor.Missing("denied")
			}
			h := monitor.HistoryView{Available: true, Latest: &monitor.Record{Sample: old, State: state}, Samples: []monitor.Sample{old}}
			r := Preview(p, monitor.Evaluate(p, current, h, 0))
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			var report struct {
				Filesystems []struct {
					History string
					Reason  string `json:"history_reason"`
				}
			}
			if err = json.Unmarshal(data, &report); err != nil {
				t.Fatal(err)
			}
			first, second := report.Filesystems[0], report.Filesystems[1]
			if first.History != "uncertain" || first.Reason != tc.reason || second.History != "current" || !strings.Contains(r.String(), "history uncertain ("+tc.reason+")") {
				t.Fatal(r)
			}
			if r.Filesystems[0].Free.Sustained || !r.Filesystems[1].Free.Sustained {
				t.Fatal(r)
			}
			if tc.name == "healthy replacement" && r.Filesystems[0].Free.Tier != "critical" {
				t.Fatal("lost provisional tier", r)
			}
			if tc.name == "unreadable sample" && len(r.Filesystems[0].Free.Transitions) != 1 {
				t.Fatal("lost availability event", r)
			}
		})
	}
}

func TestPreviewRestorationBoundary(t *testing.T) {
	p := policy.Default()
	p.Monitor.Persistence = 2 * time.Minute
	start := time.Now().UTC()
	var h monitor.HistoryView
	var current monitor.Sample
	for i := -1; i <= 2; i++ {
		current = monitor.Sample{Time: start.Add(time.Duration(i) * time.Minute), Boot: "test", Filesystems: []monitor.Filesystem{{Key: "~", Device: 1, Available: monitor.Num(10), FreeShare: monitor.Num(.1)}}}
		if i == 2 {
			break
		}
		if i < 0 {
			current.Filesystems[0].Available = monitor.Missing("offline")
		}
		v := monitor.Evaluate(p, current, h, time.Minute)
		h.Available = true
		h.Latest = &monitor.Record{Sample: current, State: v.State}
		h.Samples = append(h.Samples, current)
		h.Events = append(h.Events, v.Transitions...)
	}
	sustained := func() bool { return Preview(p, monitor.Evaluate(p, current, h, 0)).Filesystems[0].Free.Sustained }
	if !sustained() {
		t.Error("restoration at start rejected")
	}
	for i, e := range h.Events {
		if e.Subject == monitor.FSFreeSubject("~") && e.Kind == "availability" && e.Time.Equal(start) {
			h.Events[i].From, h.Events[i].To = "readable", "unreadable"
			if sustained() {
				t.Error("unreadable at start accepted")
			}
			h.Events[i] = e
			h.Events[i].Time = start.Add(time.Nanosecond)
			if sustained() {
				t.Error("later restoration accepted")
			}
			return
		}
	}
	t.Fatal("missing boundary event")
}

// Watch records the replacement before preview. Looking at Latest alone
// cannot distinguish the two recovery traces.
func TestPreviewCarriedTierIdentity(t *testing.T) {
	p := policy.Default()
	p.Monitor.ClearSamples = 3
	p.Monitor.Persistence = time.Minute
	start := time.Now().UTC()
	sample := func(minute int, device uint64, free float64) monitor.Sample {
		return monitor.Sample{Time: start.Add(time.Duration(minute) * time.Minute), Boot: "fixture",
			Filesystems: []monitor.Filesystem{{Key: "~", Device: device, Available: monitor.Num(free), FreeShare: monitor.Num(free / 100)}}}
	}
	for _, tc := range []struct {
		name                     string
		entry, recorded, current monitor.Sample
		truncate                 bool
		tier, reason             string
		sustained                bool
	}{
		{"recorded remount", sample(0, 1, 3), sample(1, 2, 60), sample(2, 2, 60), false, "critical", "device changed", false},
		{"unchanged recovery", sample(0, 2, 3), sample(1, 2, 60), sample(2, 2, 60), false, "critical", "", false},
		{"unchanged pressure", sample(0, 2, 3), sample(1, 2, 3), sample(2, 2, 3), false, "critical", "", true},
		{"entry evicted", sample(0, 2, 3), sample(1, 2, 3), sample(2, 2, 3), true, "critical", "tier entry sample missing", false},
		{"entry device unknown", sample(0, 0, 3), sample(1, 2, 3), sample(2, 2, 3), false, "critical", "device unavailable", false},
		{"missing prior OK irrelevant", sample(0, 2, 60), sample(1, 2, 60), sample(2, 2, 60), true, "ok", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var h monitor.HistoryView
			record := func(s monitor.Sample) {
				v := monitor.Evaluate(p, s, h, time.Minute)
				h.Available = true
				h.Latest = &monitor.Record{Sample: s, State: v.State}
				h.Samples = append(h.Samples, s)
				h.Events = append(h.Events, v.Transitions...)
			}
			record(tc.entry)
			record(tc.recorded)
			if tc.truncate {
				h.Samples = h.Samples[1:]
				h.Events = nil
			}
			report := Preview(p, monitor.Evaluate(p, tc.current, h, 0))
			f := report.Filesystems[0]
			if f.Available == nil || *f.Available != tc.current.Filesystems[0].Available.Num || f.Free.Tier != tc.tier || f.Free.Sustained != tc.sustained ||
				f.HistoryReason != tc.reason || (f.History == "current") != (tc.reason == "") {
				t.Fatal(report)
			}
			if tc.tier == "critical" && tc.current.Filesystems[0].FreeShare.Num > .5 {
				record(tc.current)
				cleared := Preview(p, monitor.Evaluate(p, sample(3, 2, 60), h, 0)).Filesystems[0]
				if cleared.History != "current" || cleared.Free.Tier != "ok" || len(cleared.Free.Transitions) != 1 {
					t.Fatalf("after recovery: %+v", cleared)
				}
			}
		})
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
