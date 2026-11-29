package alert

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func params() Params {
	return Params{ClearSamples: 2, Cooldown: time.Hour, MaxGap: 5 * time.Minute}
}

func f(v float64) *float64 { return &v }

var load = Rule{Direction: Higher, Warning: f(2.0), Critical: f(4.0), Margin: 0.10}
var free = Rule{Direction: Lower, Warning: f(0.15), Critical: f(0.05), Margin: 0.10}

func num(subject string, r Rule, v float64) Observation {
	return Observation{Subject: subject, Readable: true, Cond: r.Eval(v), Value: v, Host: true}
}

func unreadable(subject string) Observation {
	return Observation{Subject: subject, Readable: false, Reason: "helper missing", Host: true}
}

// run evaluates a series of observations for one subject at a fixed interval
// and returns every event plus the final state.
func run(t *testing.T, obs []Observation, step time.Duration) (State, []Event) {
	t.Helper()
	var st State
	var all []Event
	now := t0
	for _, o := range obs {
		var ev []Event
		st, ev = Evaluate(params(), st, []Observation{o}, Clock{Now: now, Boot: "b1", Interval: step})
		all = append(all, ev...)
		now = now.Add(step)
	}
	return st, all
}

func tierEvents(ev []Event) []Event {
	var out []Event
	for _, e := range ev {
		if e.Kind == KindTier {
			out = append(out, e)
		}
	}
	return out
}

func TestNumericRuleConditions(t *testing.T) {
	c := load.Eval(2.0)
	if !c.Warn || c.Crit || c.WarnClear {
		t.Fatalf("load 2.0 = %+v, want warning (inclusive), no clear", c)
	}
	if c := load.Eval(1.85); c.Warn || c.WarnClear { // inside the margin band [1.8, 2.0)
		t.Fatalf("load 1.85 = %+v, want neither warn nor clear", c)
	}
	if c := load.Eval(1.79); !c.WarnClear {
		t.Fatalf("load 1.79 = %+v, want warning clear", c)
	}
	if c := free.Eval(0.149); !c.Warn || c.Crit { // lower is worse, strict
		t.Fatalf("free 14.9%% = %+v", c)
	}
	if c := free.Eval(0.15); c.Warn {
		t.Fatalf("free 15%% must not warn (strict <)")
	}
	if c := free.Eval(0.16); c.WarnClear { // needs > 16.5%
		t.Fatalf("free 16%% = %+v, want no clear (margin 16.5%%)", c)
	}
	if c := free.Eval(0.17); !c.WarnClear {
		t.Fatalf("free 17%% = %+v, want clear", c)
	}
	if c := free.Eval(0.04); !c.Crit || !c.Warn {
		t.Fatalf("free 4%% = %+v, want critical and warning", c)
	}
}

func TestCategoricalConditions(t *testing.T) {
	if c := Category(LevelWarning); !c.Warn || c.Crit || c.WarnClear || !c.CritClear {
		t.Fatalf("warning level = %+v", c)
	}
	if c := Category(LevelNormal); c.Warn || !c.WarnClear || !c.CritClear {
		t.Fatalf("normal level = %+v", c)
	}
	if c := Category(LevelCritical); !c.Crit || !c.Warn || c.CritClear {
		t.Fatalf("critical level = %+v", c)
	}
}

func TestEnterWorseTierImmediately(t *testing.T) {
	st, ev := run(t, []Observation{num("load", load, 1.0), num("load", load, 2.5)}, time.Minute)
	if got := st.Subjects["load"].Tier; got != Warning {
		t.Fatalf("tier = %v, want warning", got)
	}
	te := tierEvents(ev)
	if len(te) != 1 || te[0].From != "ok" || te[0].To != "warning" || te[0].Suppressed || te[0].Value != 2.5 {
		t.Fatalf("events = %+v", te)
	}
}

// SC-005: oscillating within the recovery margin yields exactly one warning.
func TestOscillationWithinMarginOneTransition(t *testing.T) {
	var obs []Observation
	for i := 0; i < 20; i++ {
		v := 2.1
		if i%2 == 1 {
			v = 1.85 // below the threshold, inside the margin band
		}
		obs = append(obs, num("load", load, v))
	}
	st, ev := run(t, obs, time.Minute)
	te := tierEvents(ev)
	if len(te) != 1 || te[0].To != "warning" {
		t.Fatalf("events = %+v, want exactly one warning transition", te)
	}
	if st.Subjects["load"].Tier != Warning {
		t.Fatal("must stay in warning")
	}
}

func TestRecoveryNeedsConsecutiveClearSamples(t *testing.T) {
	obs := []Observation{
		num("load", load, 2.5),
		num("load", load, 1.0), // clear 1
		num("load", load, 1.9), // inside band: resets
		num("load", load, 1.0), // clear 1
		num("load", load, 1.0), // clear 2 -> ok
	}
	st, ev := run(t, obs, time.Minute)
	te := tierEvents(ev)
	if len(te) != 2 || te[1].From != "warning" || te[1].To != "ok" {
		t.Fatalf("events = %+v", te)
	}
	if st.Subjects["load"].Tier != OK {
		t.Fatal("not recovered")
	}
}

func TestCriticalStepsDownToWarningOrOK(t *testing.T) {
	// Critical, then values below critical recovery but still warning: -> warning.
	_, ev := run(t, []Observation{num("load", load, 5), num("load", load, 3), num("load", load, 3)}, time.Minute)
	te := tierEvents(ev)
	if len(te) != 2 || te[1].From != "critical" || te[1].To != "warning" {
		t.Fatalf("events = %+v", te)
	}
	// Inside the warning margin band (1.85): not clear of warning -> warning.
	_, ev = run(t, []Observation{num("load", load, 5), num("load", load, 1.85), num("load", load, 1.85)}, time.Minute)
	if te := tierEvents(ev); len(te) != 2 || te[1].To != "warning" {
		t.Fatalf("band events = %+v", te)
	}
	// Clear of warning too: -> ok directly.
	_, ev = run(t, []Observation{num("load", load, 5), num("load", load, 1.0), num("load", load, 1.0)}, time.Minute)
	if te := tierEvents(ev); len(te) != 2 || te[1].To != "ok" {
		t.Fatalf("clear events = %+v", te)
	}
}

func TestLowerIsWorseHysteresis(t *testing.T) {
	obs := []Observation{
		num("fs", free, 0.14), num("fs", free, 0.16), num("fs", free, 0.16), // 16% < 16.5%: stays
		num("fs", free, 0.20), num("fs", free, 0.20),
	}
	st, ev := run(t, obs, time.Minute)
	te := tierEvents(ev)
	if len(te) != 2 || te[1].To != "ok" {
		t.Fatalf("events = %+v", te)
	}
	if st.Subjects["fs"].Tier != OK {
		t.Fatal("tier")
	}
}

func TestCompoundConditions(t *testing.T) {
	// Compound rules arrive as precomputed conditions; the engine applies the
	// same hysteresis to them.
	hot := Observation{Subject: "swap", Readable: true, Cond: Conditions{Warn: true}, Host: true}
	band := Observation{Subject: "swap", Readable: true, Cond: Conditions{WarnClear: false, CritClear: true}, Host: true}
	clear := Observation{Subject: "swap", Readable: true, Cond: Conditions{WarnClear: true, CritClear: true}, Host: true}
	st, ev := run(t, []Observation{hot, band, band, clear, clear}, time.Minute)
	if te := tierEvents(ev); len(te) != 2 || te[0].To != "warning" || te[1].To != "ok" || st.Subjects["swap"].Tier != OK {
		t.Fatalf("events = %+v", te)
	}
}

func TestCooldownSuppressionAndRise(t *testing.T) {
	// warning, recover, warning again within the hour: second entry suppressed
	// and so is the recovery that pairs with it; a rise to critical is not.
	obs := []Observation{
		num("load", load, 2.5),                         // ok->warning (reported)
		num("load", load, 1.0), num("load", load, 1.0), // warning->ok (paired with reported entry: not suppressed)
		num("load", load, 2.5),                         // ok->warning within cooldown: suppressed
		num("load", load, 1.0), num("load", load, 1.0), // warning->ok: suppressed (pairs with suppressed entry)
		num("load", load, 4.5), // ok->critical: rise above reported tier: never suppressed
	}
	_, ev := run(t, obs, time.Minute)
	te := tierEvents(ev)
	want := []struct {
		to   string
		supp bool
	}{{"warning", false}, {"ok", false}, {"warning", true}, {"ok", true}, {"critical", false}}
	if len(te) != len(want) {
		t.Fatalf("events = %+v", te)
	}
	for i, w := range want {
		if te[i].To != w.to || te[i].Suppressed != w.supp {
			t.Fatalf("event %d = %+v, want to=%s suppressed=%v", i, te[i], w.to, w.supp)
		}
	}
}

func TestCooldownExpiresAllowsReport(t *testing.T) {
	obs := []Observation{
		num("load", load, 2.5), num("load", load, 1.0), num("load", load, 1.0), num("load", load, 2.5),
	}
	_, ev := run(t, obs, 40*time.Minute) // entries 120 minutes apart
	te := tierEvents(ev)
	if len(te) != 3 || te[2].To != "warning" || te[2].Suppressed {
		t.Fatalf("events = %+v", te)
	}
}

func TestUnreadableKeepsTierAndAvailabilityEvents(t *testing.T) {
	obs := []Observation{
		num("load", load, 4.5), // critical
		unreadable("load"),     // keeps critical, availability event
		unreadable("load"),     // no repeat
		num("load", load, 4.6), // readable again: availability event; stays critical (no tier event)
		unreadable("load"),     // unreadable again within cooldown: suppressed availability event
	}
	st, ev := run(t, obs, time.Minute)
	var avail []Event
	for _, e := range ev {
		if e.Kind == KindAvailability {
			avail = append(avail, e)
		}
	}
	if len(avail) != 3 || avail[0].To != "unreadable" || avail[0].Suppressed || avail[1].To != "readable" ||
		avail[1].Suppressed || avail[2].To != "unreadable" || !avail[2].Suppressed {
		t.Fatalf("availability events = %+v", avail)
	}
	if te := tierEvents(ev); len(te) != 1 {
		t.Fatalf("tier events = %+v, want only the initial critical", te)
	}
	s := st.Subjects["load"]
	if s.Tier != Critical || s.Readable {
		t.Fatalf("state = %+v, want retained critical, unreadable", s)
	}
}

func TestUnreadableNeverBecomesOK(t *testing.T) {
	st, _ := run(t, []Observation{num("load", load, 2.5), unreadable("load"), unreadable("load"), unreadable("load")}, time.Minute)
	if st.Subjects["load"].Tier != Warning {
		t.Fatal("unreadable subject recovered without a readable value")
	}
}

func TestStaleStateEvaluatedAfresh(t *testing.T) {
	var st State
	st, _ = Evaluate(params(), st, []Observation{num("load", load, 2.5)}, Clock{Now: t0, Boot: "b1", Interval: time.Minute})
	// Too old: max(5m, 2*1m) = 5m.
	st2, ev := Evaluate(params(), st, []Observation{num("load", load, 2.5)}, Clock{Now: t0.Add(6 * time.Minute), Boot: "b1", Interval: time.Minute})
	if !st2.Stale {
		t.Fatal("old state not flagged stale")
	}
	if te := tierEvents(ev); len(te) != 1 || te[0].From != "ok" || te[0].Suppressed {
		t.Fatalf("fresh evaluation events = %+v", te)
	}
	// Another boot.
	st3, _ := Evaluate(params(), st, []Observation{num("load", load, 1.0)}, Clock{Now: t0.Add(time.Minute), Boot: "b2", Interval: time.Minute})
	if !st3.Stale || st3.Subjects["load"].Tier != OK {
		t.Fatalf("other-boot state = %+v", st3)
	}
	// A long interval stretches the bound: 2*1h.
	st, _ = Evaluate(params(), State{}, []Observation{num("load", load, 2.5)}, Clock{Now: t0, Boot: "b1", Interval: time.Hour})
	st4, _ := Evaluate(params(), st, []Observation{num("load", load, 2.5)}, Clock{Now: t0.Add(time.Hour), Boot: "b1", Interval: time.Hour})
	if st4.Stale {
		t.Fatal("state within 2x interval flagged stale")
	}
}

func TestVanishedSubjectsDropped(t *testing.T) {
	var st State
	st, _ = Evaluate(params(), st, []Observation{num("a", load, 2.5), num("b", load, 2.5)}, Clock{Now: t0, Boot: "b1", Interval: time.Minute})
	st, _ = Evaluate(params(), st, []Observation{num("a", load, 2.5)}, Clock{Now: t0.Add(time.Minute), Boot: "b1", Interval: time.Minute})
	if _, ok := st.Subjects["b"]; ok || len(st.Subjects) != 1 {
		t.Fatalf("subjects = %v", st.Subjects)
	}
}

func TestOverall(t *testing.T) {
	st, _ := Evaluate(params(), State{}, []Observation{num("load", load, 1.0), num("fs", free, 0.5)}, Clock{Now: t0, Boot: "b1", Interval: time.Minute})
	if got := Overall(st); got != "ok" {
		t.Fatalf("overall = %s", got)
	}
	st, _ = Evaluate(params(), st, []Observation{num("load", load, 1.0), unreadable("fs")}, Clock{Now: t0.Add(time.Minute), Boot: "b1", Interval: time.Minute})
	if got := Overall(st); got != "unknown" {
		t.Fatalf("overall with unreadable host metric = %s", got)
	}
	// A non-host unreadable subject does not make the overall unknown.
	st, _ = Evaluate(params(), State{}, []Observation{num("load", load, 1.0), {Subject: "kz", Readable: false, Reason: "zone not present"}},
		Clock{Now: t0, Boot: "b1", Interval: time.Minute})
	if got := Overall(st); got != "ok" {
		t.Fatalf("overall with non-host unreadable = %s", got)
	}
	// Retained critical on an unreadable subject counts as critical.
	st, _ = Evaluate(params(), State{}, []Observation{num("load", load, 9)}, Clock{Now: t0, Boot: "b1", Interval: time.Minute})
	st, _ = Evaluate(params(), st, []Observation{unreadable("load")}, Clock{Now: t0.Add(time.Minute), Boot: "b1", Interval: time.Minute})
	if got := Overall(st); got != "critical" {
		t.Fatalf("overall with retained critical = %s", got)
	}
	if got := Display(st.Subjects["load"]); got != "unknown" {
		t.Fatalf("display of unreadable = %s", got)
	}
}

func TestEventsCarryThreshold(t *testing.T) {
	_, ev := run(t, []Observation{{Subject: "load", Readable: true, Cond: load.Eval(4.5), Value: 4.5, WarnThreshold: 2.0, CritThreshold: 4.0, Host: true}}, time.Minute)
	if len(ev) != 1 || ev[0].Threshold != 4.0 {
		t.Fatalf("events = %+v, want threshold of the entered tier", ev)
	}
}

// Review pass 1: the persisted interval is in seconds, like every other
// duration in history records.
func TestStateJSONIntervalSeconds(t *testing.T) {
	st, _ := Evaluate(params(), State{}, []Observation{num("load", load, 2.5)}, Clock{Now: t0, Boot: "b1", Interval: 90 * time.Second})
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"interval":90`) {
		t.Fatalf("state JSON = %s, want interval in seconds", b)
	}
	var back State
	if err := json.Unmarshal(b, &back); err != nil || back.Interval != 90*time.Second || back.Subjects["load"].Tier != Warning {
		t.Fatalf("round trip = %+v %v", back, err)
	}
}

// Review pass 5: an unidentifiable boot never carries state across.
func TestEmptyBootIsStale(t *testing.T) {
	st, _ := Evaluate(params(), State{}, []Observation{num("load", load, 2.5)}, Clock{Now: t0, Boot: "", Interval: time.Minute})
	next, ev := Evaluate(params(), st, []Observation{num("load", load, 2.5)}, Clock{Now: t0.Add(time.Minute), Boot: "", Interval: time.Minute})
	if !next.Stale || len(ev) != 1 {
		t.Fatalf("empty boot: stale=%v events=%+v", next.Stale, ev)
	}
}

// Review pass 6: unknown persisted tiers fail to decode.
func TestUnknownTierRejected(t *testing.T) {
	var s SubjectState
	if err := json.Unmarshal([]byte(`{"tier":"warnng","readable":true}`), &s); err == nil {
		t.Fatal("unknown tier decoded")
	}
	if err := json.Unmarshal([]byte(`{"tier":"critical","readable":true}`), &s); err != nil || s.Tier != Critical {
		t.Fatalf("critical = %+v %v", s, err)
	}
}
