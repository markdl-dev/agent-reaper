package monitor

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func lossSample(minute int, drop int64) Sample {
	s := at(minute)
	f := &s.Filesystems[0]
	f.Device = 7
	f.Available = Num(float64((400 << 30) - drop))
	s.recordInterval = time.Minute
	return s
}

func TestLossCapacityOrder(t *testing.T) {
	a, mid, b := lossSample(0, 0), lossSample(1, 1<<30), lossSample(2, 3<<30)
	for _, s := range []*Sample{&a, &mid, &b} {
		f := &s.Filesystems[0]
		f.Total, f.Free = Num(500<<30), f.Available
	}
	p := alert.Params{MaxGap: 2 * time.Minute}
	if !validMetrics(a) || len(rapidLoss(b, []Sample{a, mid}, p)) != 1 {
		t.Fatal("equal free and available without exact counts must remain usable")
	}
	for _, s := range []*Sample{&a, &mid, &b} {
		f := &s.Filesystems[0]
		f.Free = Num(390 << 30)
		if validMetrics(*s) {
			t.Errorf("history accepted available above free at %v", s.Time)
		}
		if alerts := rapidLoss(b, []Sample{a, mid}, p); comparableVolume(*f) || len(alerts) != 0 {
			t.Errorf("accepted available above free at %v", s.Time)
		}
		f.Free = Missing("fixture")
		if !validMetrics(*s) || comparableVolume(*f) {
			t.Errorf("missing free should remain readable only for pressure at %v", s.Time)
		}
		f.Free = f.Available
	}
}

func TestRapidLossWindow(t *testing.T) {
	p := alert.Params{MaxGap: 15 * time.Minute}
	for _, tc := range []struct {
		minute int
		drop   int64
		want   int
	}{
		{15, 2<<30 - 1, 0}, {15, 2 << 30, 0}, {15, 2<<30 + 1, 1}, {16, 3 << 30, 0}, {0, 3 << 30, 0},
	} {
		s := lossSample(tc.minute, tc.drop)
		got := rapidLoss(s, []Sample{lossSample(0, 0)}, p)
		if len(got) != tc.want {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
	s := lossSample(15, 3<<30)
	for _, mutate := range []func(*Sample){
		func(a *Sample) { a.Boot = "other" }, func(a *Sample) { a.Filesystems[0].Device = 8 },
		func(a *Sample) { a.Filesystems[0].Total = Num(900e9) }, func(a *Sample) { a.Filesystems[0].Available = Missing("gap") },
		func(a *Sample) { a.Filesystems = nil }, func(a *Sample) { a.Time = s.Time.Add(time.Minute) },
	} {
		mid := lossSample(10, 0)
		mutate(&mid)
		if len(rapidLoss(s, []Sample{lossSample(0, 0), mid}, p)) != 0 {
			t.Fatal("crossed gap")
		}
	}
	if len(rapidLoss(s, nil, p))+len(rapidLoss(s, []Sample{lossSample(0, 0)}, alert.Params{MaxGap: 5 * time.Minute})) != 0 {
		t.Fatal("missing or stale")
	}
}

func TestRapidLossRecordedOnce(t *testing.T) {
	d := privateState(t)
	for i, drop := range []int64{2 << 30, 0, 1 << 30, 3 << 30, 4 << 30, 0, 3 << 30} {
		s := lossSample(i, drop)
		alias := s.Filesystems[0]
		alias.Key = "second"
		s.Filesystems = append(s.Filesystems, alias)
		r := recorder(d).Record(s, fixed(nil))
		if !r.Recorded {
			t.Fatal(r.Reason)
		}
		a := r.View.LossAlerts
		if start, ok := map[int]int{3: 1, 6: 5}[i]; ok {
			if len(a) != 1 || a[0].Lost != 3<<30 || !a[0].Start.Equal(at(start).Time) {
				t.Fatalf("%d %+v", i, a)
			}
		} else if len(a) != 0 {
			t.Fatalf("duplicate %d %+v", i, a)
		}
	}
}

func TestLossEvidence(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	a.Swap.Used = Num(0)
	b.Swap.Used = Num(1 << 30)
	for i, k := range []string{"build", "emulator", "agent", "project", "cache"} {
		x := LossScope{Kind: k, Stamp: "0123456789abcdef", Device: 7, Bytes: new(int64)}
		a.LossScopes = append(a.LossScopes, x)
		n := int64(i+1) << 29
		x.Bytes = &n
		b.LossScopes = append(b.LossScopes, x)
	}
	r := rapidLoss(b, []Sample{a}, alert.Params{})[0]
	if *r.SwapDelta != 1<<30 || len(r.Changes) != 5 || r.Unattributed != 1<<29 || r.CreditScope != 5 {
		t.Fatalf("%+v", r)
	}
	b.Swap.Used = Missing("unknown")
	b.LossScopes[0].Device = 8
	b.LossScopes[1].Stamp = "1123456789abcdef"
	b.LossScopes[2].Bytes = nil
	a.LossScopes[3].Bytes = nil
	a.LossScopes[4].Kind = "project"
	r = rapidLoss(b, []Sample{a}, alert.Params{})[0]
	if r.SwapDelta != nil || len(r.Changes) != 0 || r.Unattributed != r.Lost || len(r.Gaps) < 6 {
		t.Fatalf("%+v", r)
	}
}

func TestLossNegativeAndAgentEvidence(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	b.Swap.Used = Num(0)
	n := int64(1 << 30)
	a.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: &n}}
	b.LossScopes = []LossScope{a.LossScopes[0]}
	b.LossScopes[0].Bytes = new(int64)
	e := AgentEntry{Identity: AgentIdentity{PID: 1, StartUS: 2, ExeHash: exeHash("fixture")}, Harness: "test"}
	a.Agents = &AgentView{Avail: Avail, Entries: []AgentEntry{e}}
	b.Agents = &AgentView{Avail: Avail, Entries: []AgentEntry{e}}
	r := explainLoss([]Sample{a}, b, 7, 3<<30)
	if r.AgentMatches != 1 || *r.SwapDelta >= 0 || r.Changes[0].Delta != -n || r.Unattributed != r.Lost {
		t.Fatalf("%+v", r)
	}
	b.Agents.Entries[0].Identity.StartUS++
	if explainLoss([]Sample{a}, b, 7, 3<<30).AgentMatches != 0 {
		t.Fatal("PID reuse")
	}
}

func TestLossRecordValidation(t *testing.T) {
	d := privateState(t)
	for _, x := range []LossScope{
		{Kind: "arbitrary", Gap: "incomplete"},
		{Kind: "cache", Gap: "private"},
		{Kind: "cache", Bytes: new(int64), Stamp: "0123456789abcdef", Device: 7, Gap: "incomplete"},
		{Kind: "cache", Bytes: new(int64), Stamp: "path", Device: 7},
	} {
		s := lossSample(0, 0)
		s.LossScopes = []LossScope{x}
		if recorder(d).Record(s, fixed(nil)).Recorded {
			t.Fatal("invalid evidence recorded")
		}
	}
}

func TestLossSeparateDevicesAndClampedEstimate(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	for _, s := range []*Sample{&a, &b} {
		f := s.Filesystems[0]
		f.Key = "other"
		f.Device = 9
		s.Filesystems = append(s.Filesystems, f)
	}
	n := int64(5 << 30)
	a.LossScopes = []LossScope{{Kind: "build", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
	b.LossScopes = []LossScope{a.LossScopes[0]}
	b.LossScopes[0].Bytes = &n
	got := rapidLoss(b, []Sample{a}, alert.Params{})
	if len(got) != 2 || got[0].Unattributed != 0 || got[1].Unattributed != got[1].Lost || len(got[1].Changes) != 0 {
		t.Fatalf("%+v", got)
	}
	a.Time = b.Time.Add(-lossWindow - time.Nanosecond)
	if len(rapidLoss(b, []Sample{a}, alert.Params{MaxGap: time.Hour})) != 0 {
		t.Fatal("outside rolling window")
	}
}

func TestLossCoverage(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 0)
	if len(lossGaps(b, nil, alert.Params{})) == 0 || len(lossGaps(b, []Sample{a}, alert.Params{})) != 0 {
		t.Fatal("baseline coverage")
	}
	b.Time = a.Time.Add(6 * time.Minute)
	b.LossScopes = []LossScope{{Kind: "project", Gap: "timeout"}}
	if len(lossGaps(b, []Sample{a}, alert.Params{MaxGap: 5 * time.Minute})) != 2 {
		t.Fatal("missing stale or timeout reason")
	}
}

func TestLossLargeVolume(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 0)
	n := uint64(1<<55) + 1
	c := HostCollector{Src: Sources{Statfs: func(string) (FSInfo, error) {
		return FSInfo{Dev: 7, Total: 1 << 56, Avail: n, Free: n}, nil
	}}}
	a.Filesystems[0] = c.filesystem(FSTarget{Key: "~"})
	n -= lossLimit + 1
	b.Filesystems[0] = c.filesystem(FSTarget{Key: "~"})
	if got := rapidLoss(b, []Sample{a}, alert.Params{}); len(got) != 1 || got[0].Lost != lossLimit+1 {
		t.Fatal(got)
	}
}

func TestLossPressureWindow(t *testing.T) {
	p := policy.Default()
	p.Monitor.RateWindow, p.Monitor.Persistence, p.Monitor.MaxGap = 5*time.Minute, 5*time.Minute, 5*time.Minute
	r := recorder(privateState(t))
	r.Window = HistoryWindow(p)
	if r.Window != 10*time.Minute {
		t.Errorf("pressure window = %v", r.Window)
	}
	for i, drop := range []int64{0, 1 << 30, 1 << 30, 3 << 30} {
		s := lossSample(i*4, drop)
		if i == 1 || i == 2 {
			s.Swap.Swapouts = Missing("fixture")
		}
		if i == 3 {
			s.Swap = Swap{Total: Num(12e9), Used: Num(9e9), Swapouts: Num(11)}
		}
		res := r.Record(s, func(s Sample, h HistoryView) View { return Evaluate(p, s, h, r.Interval) })
		if !res.Recorded {
			t.Fatal(res.Reason)
		}
		if i == 3 {
			v := res.View
			if v.Derived.SwapoutsGrew.Avail != InsufficientHx || byS(v.Observations)[SubjSwap].Cond.Warn {
				t.Errorf("swap = %+v", byS(v.Observations)[SubjSwap])
			}
			if len(v.LossAlerts) != 1 || v.LossAlerts[0].Lost != 3<<30 {
				t.Errorf("lost older peak: %+v", v.LossAlerts)
			}
		}
	}
}

func TestLossRoundedCapacity(t *testing.T) {
	r := recorder(privateState(t))
	fi := FSInfo{Dev: 7, Total: 1 << 63, Avail: 400 << 30, Free: 400 << 30}
	c := HostCollector{Src: Sources{Statfs: func(string) (FSInfo, error) { return fi, nil }}}
	for i := range 3 {
		s := lossSample(i, 0)
		s.Filesystems[0] = c.filesystem(FSTarget{Key: "~"})
		res := r.Record(s, fixed(nil))
		if !res.Recorded {
			t.Fatal(res.Reason)
		}
		if i == 1 && (len(res.View.LossAlerts) != 0 || len(res.View.LossGaps) == 0) {
			t.Errorf("capacity change missed: %+v", res.View.LossAlerts)
		}
		if i == 2 && len(res.View.LossAlerts) != 1 {
			t.Error("missing crossing on stable large volume")
		}
		fi.Total = 1<<63 + 512
		fi.Avail -= 3 << 30
	}
}

func TestLossPersistence(t *testing.T) {
	a, mid, b := lossSample(0, 0), lossSample(1, 1<<30), lossSample(2, 3<<30)
	mid.Swap.Used = Num(2e9)
	for i, s := range []*Sample{&a, &mid, &b} {
		n := int64(i) << 29
		s.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: &n}}
	}
	got := rapidLoss(b, []Sample{a, mid}, alert.Params{})[0].Interpretation
	if !strings.Contains(got, "Host swap use rose temporarily") || !strings.Contains(got, "Scope 1 growth persisted") {
		t.Error(got)
	}
	mid.LossScopes[0].Stamp = "1123456789abcdef"
	for _, hist := range [][]Sample{{a}, {a, mid}} {
		got = rapidLoss(b, hist, alert.Params{})[0].Interpretation
		if !strings.Contains(got, "Scope 1 persistence is unknown") || strings.Contains(got, "Scope 1 growth persisted") {
			t.Error(got)
		}
	}
}

func TestLossExactDecoding(t *testing.T) {
	s := lossSample(0, 0)
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	decode := func(fields string) (Sample, bool) {
		line := strings.Replace(string(data), `"device":7,`, `"device":7,`+fields, 1)
		var got Sample
		err := json.Unmarshal([]byte(line), &got)
		return got, err == nil && validMetrics(got)
	}
	legacy, ok := decode("")
	if !ok || len(rapidLoss(lossSample(1, 3<<30), []Sample{legacy}, alert.Params{MaxGap: time.Minute})) != 1 {
		t.Fatal("missing exact counts broke valid baseline")
	}
	for _, field := range []string{"exact_available_bytes", "exact_total_bytes"} {
		for _, value := range []string{"0", "null", "-1", "1.5", `"0"`, "18446744073709551616"} {
			if _, ok := decode(`"` + field + `":` + value + ","); ok {
				t.Errorf("accepted %s = %s", field, value)
			}
		}
	}
}

func TestLossExactRecordFields(t *testing.T) {
	for _, fields := range []string{
		`"exact_total_bytes":9007199254740992,"exact_total_bytes":9007199254740992`,
		`"exact_available_bytes":9007199254740992,"EXACT_AVAILABLE_BYTES":9007199254740993`,
		`"exact_total_bytes":9007199254740992,"extra":1`,
	} {
		line := `{"sample":{"filesystems":[{` + fields + `}]}}`
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err == nil {
			t.Errorf("accepted filesystem fields %s", fields)
		}
	}
}

func TestLossExactRoundTrip(t *testing.T) {
	s := lossSample(0, 0)
	f := &s.Filesystems[0]
	f.Total, f.ExactTotal = Num(1<<55), 1<<55
	f.Free = Num(1 << 54)
	f.Available, f.ExactAvailable = Num(1<<54), 1<<54+1
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var got Sample
	if err := json.Unmarshal(data, &got); err != nil || !validMetrics(got) ||
		!comparableVolume(got.Filesystems[0]) || availableBytes(got.Filesystems[0]) != 1<<54+1 {
		t.Fatalf("lost exact reading: %v, %v", got.Filesystems, err)
	}
	dup := strings.Replace(string(data), `"exact_total_bytes":`, `"exact_total_bytes":9007199254740992,"exact_total_bytes":`, 1)
	var bad Sample
	if json.Unmarshal([]byte(dup), &bad) == nil && validMetrics(bad) {
		t.Fatal("accepted conflicting exact totals")
	}
}

func TestLossExactHistory(t *testing.T) {
	s := lossSample(0, 0)
	f := &s.Filesystems[0]
	f.Total = Num(1 << 53)
	if !validMetrics(s) || comparableVolume(*f) {
		t.Fatal("legacy rounded capacity must remain readable only for pressure")
	}
	f.ExactTotal = 1 << 53
	if !validMetrics(s) || !comparableVolume(*f) {
		t.Fatal("exact boundary rejected")
	}
	f.ExactTotal = 1 << 54
	if validMetrics(s) || comparableVolume(*f) {
		t.Fatal("inconsistent capacity accepted")
	}
	f.ExactTotal = 1 << 53
	f.Free = Num(1 << 53)
	f.Available = Num(1 << 53)
	f.ExactAvailable = 1<<53 + 1
	if validMetrics(s) || comparableVolume(*f) {
		t.Fatal("rounded available bytes exceed exact capacity")
	}
}

func TestLossPreviousWindow(t *testing.T) {
	// Only the previous window includes minute zero. The alias must
	// neither supply a peak nor hide a crossing on the first target.
	for _, drop := range []int64{2 << 30, 2<<30 + 1} {
		a, b, c := lossSample(0, 0), lossSample(15, drop), lossSample(30, drop+3<<30)
		b.recordMaxGap = lossWindow
		alias := a.Filesystems[0]
		alias.Key = "second"
		alias.Available = Num(450 << 30)
		a.Filesystems = append(a.Filesystems, alias)
		got := rapidLoss(c, []Sample{a, b}, alert.Params{MaxGap: lossWindow})
		if drop == lossLimit {
			if len(got) != 1 || !got[0].Start.Equal(b.Time) || got[0].Lost != 3<<30 {
				t.Fatalf("current window: %v", got)
			}
		} else if len(got) != 0 {
			t.Fatalf("repeated crossing: %v", got)
		}
	}
}

func TestLossGapHistory(t *testing.T) {
	if !validLoss(Record{}) {
		t.Fatal("legacy history rejected")
	}
	for _, gap := range []time.Duration{-1, 0, 10*time.Second - 1, time.Hour + 1} {
		if validLoss(Record{LossMaxGap: &gap}) {
			t.Fatalf("accepted invalid gap %v", gap)
		}
	}
	a, b, c := lossSample(0, 0), lossSample(1, 3<<30), lossSample(2, 6<<30)
	if got := rapidLoss(c, []Sample{a, b}, alert.Params{MaxGap: time.Minute}); len(got) != 1 {
		t.Fatal("history without a gap setting suppressed the alert")
	}
}

func TestLossRollingRestart(t *testing.T) {
	d := privateState(t)
	for i, drop := range []int64{0, 1, 2, 3, 4, 5, 5, 5, 5, 8} {
		s := lossSample(i*5, drop<<30)
		s.Time = fixedNow.Truncate(24 * time.Hour).Add(time.Duration(i*5-2) * time.Minute)
		r := recorder(d)
		r.Window = 10 * time.Minute
		res := r.Record(s, fixed(nil))
		// At minute 20 the original peak is gone, but minutes 5 to 20
		// still show a 3 GiB drop. Minute 30 clears it.
		want := 0
		if i == 3 || i == 9 {
			want = 1
		}
		if !res.Recorded || len(res.View.LossAlerts) != want {
			t.Fatalf("sample %d: %+v", i, res)
		}
	}
}

func TestLossCurrentFailureWithoutBaseline(t *testing.T) {
	b := lossSample(10, 0)
	b.Filesystems[0].Available = Missing("fixture")
	for reason, hist := range map[string][]Sample{"baseline": nil, "stale": {lossSample(0, 0)}} {
		gaps := lossGaps(b, hist, alert.Params{MaxGap: 5 * time.Minute})
		if len(gaps) != 2 || !strings.Contains(gaps[0], reason) ||
			!strings.Contains(gaps[1], "filesystem 1") {
			t.Errorf("coverage: %v", gaps)
		}
	}
}

func TestLossSkippedScopeEvidence(t *testing.T) {
	for _, gap := range []string{"budget_exhausted", "disabled_after_timeout"} {
		a, b := lossSample(0, 0), lossSample(1, 3<<30)
		a.LossScopes = []LossScope{{Kind: "cache", Gap: gap}}
		b.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
		if !validLoss(Record{LossScopes: a.LossScopes}) || !strings.Contains(strings.Join(explainLoss([]Sample{a}, b, 7, 3<<30).Gaps, " "), gap) {
			t.Errorf("lost baseline gap %q", gap)
		}
	}
}

func TestLossIntervalMismatch(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(0, 3<<30)
	gap := 10 * time.Second
	b.Time = a.Time.Add(20*time.Second + 500*time.Nanosecond)
	r := Record{V: RecordVersion, Type: "sample", Boot: a.Boot, Sample: a, Interval: 10, LossMaxGap: &gap,
		State: alert.State{Time: a.Time, Boot: a.Boot, Interval: gap, Subjects: map[string]alert.SubjectState{}}}
	if !validRecord(r) {
		t.Fatal("matching intervals rejected")
	}
	r.State.Interval += time.Nanosecond
	if validRecord(r) {
		t.Error("one nanosecond mismatch accepted")
	}
	r.State.Interval = gap + 500*time.Nanosecond
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	st, err := history.OpenForWrite(privateState(t).Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Append(history.SeriesSample, a.Time, line); err != nil {
		t.Fatal(err)
	}
	h := LoadHistory(st, a.Time, b.Time)
	if got := rapidLoss(b, h.Samples, alert.Params{MaxGap: gap}); !h.Available || h.Skipped != 1 || len(got) != 0 {
		t.Fatalf("mismatched baseline: %s skipped=%d alerts=%+v", h.Reason, h.Skipped, got)
	}
}

func TestLossFractionalInterval(t *testing.T) {
	for _, tc := range []struct {
		elapsed time.Duration
		want    int
	}{
		{32004 * time.Millisecond, 1},
		{32004*time.Millisecond + time.Nanosecond, 0},
	} {
		r := recorder(privateState(t))
		r.Interval = 16002 * time.Millisecond
		r.Params.MaxGap = 10 * time.Second
		a, b := lossSample(0, 0), lossSample(0, 3<<30)
		b.Time = a.Time.Add(tc.elapsed)
		if res := r.Record(a, fixed(nil)); !res.Recorded {
			t.Fatal(res.Reason)
		}
		res := r.Record(b, fixed(nil))
		got := res.View.LossAlerts
		if !res.Recorded || len(got) != tc.want || (tc.want == 1 && got[0].Lost != 3<<30) {
			t.Fatalf("after %v: %s alerts=%+v, want %d", tc.elapsed, res.Reason, got, tc.want)
		}
	}
}

func TestLossHistoryUnits(t *testing.T) {
	gap := 5 * time.Minute
	const interval = 16002 * time.Millisecond
	line, err := json.Marshal(Record{
		Interval:   interval.Seconds(),
		State:      alert.State{Interval: interval},
		LossMaxGap: &gap,
	})
	if err != nil {
		t.Fatal(err)
	}
	var fields struct {
		Interval float64 `json:"interval"`
		Gap      int64   `json:"loss_max_gap_ns"`
		State    struct {
			Interval float64 `json:"interval"`
		} `json:"state"`
	}
	if err := json.Unmarshal(line, &fields); err != nil {
		t.Fatal(err)
	}
	if fields.Interval != 16.002 || fields.State.Interval != 16.002 || fields.Gap != 300000000000 {
		t.Fatalf("unexpected history units: %s", line)
	}
	var back Record
	if err := json.Unmarshal(line, &back); err != nil || back.State.Interval != interval || back.LossMaxGap == nil || *back.LossMaxGap != gap {
		t.Fatalf("history round trip: %+v, %v", back, err)
	}
}

func TestLossRestartGapPolicy(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Params.MaxGap = 10 * time.Minute
	for i, s := range []Sample{lossSample(0, 0), lossSample(10, 3<<30)} {
		res := r.Record(s, fixed(nil))
		if !res.Recorded || len(res.View.LossAlerts) != i {
			t.Fatalf("seed crossing: %s %v", res.Reason, res.View.LossAlerts)
		}
	}
	// The restarted recorder allows only five minutes between readings.
	res := recorder(d).Record(lossSample(11, 6<<30), fixed(nil))
	got := res.View.LossAlerts
	if !res.Recorded || len(got) != 1 || got[0].Lost != 3<<30 || !got[0].Start.Equal(at(10).Time) {
		t.Fatalf("fresh crossing: %s %v", res.Reason, got)
	}
}

func TestLossRelaxedGapPolicy(t *testing.T) {
	for _, tc := range []struct {
		minute, gap, wantFirst int
	}{
		{5, 5, 1},
		{10, 5, 0},
		{10, 10, 1}, // The crossing sample changed policy after the baseline.
	} {
		d := privateState(t)
		r := recorder(d)
		if res := r.Record(lossSample(0, 0), fixed(nil)); !res.Recorded {
			t.Fatal(res.Reason)
		}
		r.Params.MaxGap = time.Duration(tc.gap) * time.Minute
		first := r.Record(lossSample(tc.minute, 3<<30), fixed(nil))
		if !first.Recorded || len(first.View.LossAlerts) != tc.wantFirst {
			t.Fatalf("%+v before restart: %s %v", tc, first.Reason, first.View.LossAlerts)
		}
		restarted := recorder(d)
		restarted.Params.MaxGap = 10 * time.Minute
		next := restarted.Record(lossSample(tc.minute+1, 6<<30), fixed(nil))
		if !next.Recorded || len(next.View.LossAlerts)+len(first.View.LossAlerts) != 1 {
			t.Fatalf("%+v after restart: %s %v", tc, next.Reason, next.View.LossAlerts)
		}
	}
}

func TestLossChangedKindAfterTimeout(t *testing.T) {
	d := privateState(t)
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	a.LossScopes = []LossScope{{Kind: "cache", Gap: "timeout"}}
	b.LossScopes = []LossScope{{Kind: "build", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
	if res := recorder(d).Record(a, fixed(nil)); !res.Recorded {
		t.Fatal(res.Reason)
	}
	res := recorder(d).Record(b, fixed(nil))
	if !res.Recorded || len(res.View.LossAlerts) != 1 {
		t.Fatalf("missing crossing: %s", res.Reason)
	}
	got := res.View.LossAlerts[0]
	gaps := strings.Join(got.Gaps, " ")
	if !strings.Contains(gaps, "scope 1 changed from cache to build") ||
		!strings.Contains(gaps, "scope 1 (cache) baseline timeout") ||
		strings.Contains(gaps, "(build) baseline timeout") || len(got.Changes) != 0 || got.Unattributed != got.Lost {
		t.Fatal(gaps)
	}
}

func TestLossHostBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, budget := range []time.Duration{50 * time.Millisecond, time.Second} {
			c := collector(darwinFake())
			c.Budget = budget
			s := c.CollectWithLoss(t.Context(), func(remaining time.Duration) []LossScope {
				time.Sleep(min(remaining, 250*time.Millisecond))
				return []LossScope{{Kind: "cache", Gap: "timeout"}}
			})
			want := budget == 50*time.Millisecond
			if s.Overrun != want || (len(s.BudgetReasons) != 0) != want || s.LossScopes[0].Gap != "timeout" {
				t.Errorf("budget %v: overrun %t, reasons %v, scopes %v", budget, s.Overrun, s.BudgetReasons, s.LossScopes)
			}
		}
	})
}

func TestLossRemovedScopeAfterTimeout(t *testing.T) {
	d := privateState(t)
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	a.LossScopes = []LossScope{{Kind: "cache", Gap: "timeout"}}
	if res := recorder(d).Record(a, fixed(nil)); !res.Recorded {
		t.Fatal(res.Reason)
	}
	res := recorder(d).Record(b, fixed(nil))
	if !res.Recorded || len(res.View.LossAlerts) != 1 {
		t.Fatalf("missing crossing: %s", res.Reason)
	}
	got := res.View.LossAlerts[0]
	gaps := strings.Join(got.Gaps, " ")
	if !strings.Contains(gaps, "directory scope list changed") ||
		!strings.Contains(gaps, "scope 1 (cache) baseline timeout") ||
		len(got.Changes) != 0 || got.Unattributed != 3<<30 {
		t.Fatalf("%+v", got)
	}
}

func TestLossDisabledHostBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, gap := range []string{"disabled_after_timeout", "budget_exhausted"} {
			c := collector(darwinFake())
			c.Src.Statfs = func(string) (FSInfo, error) {
				time.Sleep(2 * c.Budget)
				return FSInfo{}, nil
			}
			s := c.CollectWithLoss(t.Context(), func(left time.Duration) []LossScope {
				if left > 0 {
					t.Fatal("expected host budget exhaustion")
				}
				return []LossScope{{Kind: "cache", Gap: gap}}
			})
			time.Sleep(2 * c.Budget) // Let the delayed sources finish.
			if !s.Overrun || len(s.BudgetReasons) == 0 || s.LossScopes[0].Gap != gap ||
				strings.Contains(strings.Join(s.BudgetReasons, " "), "loss directories") != (gap == "budget_exhausted") {
				t.Errorf("%s: %v", gap, s.BudgetReasons)
			}
		}
	})
}

func TestLossHistoryFields(t *testing.T) {
	s := lossSample(1, 3<<30)
	state := alert.State{Time: s.Time, Boot: s.Boot, Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}
	line, err := json.Marshal(Record{V: RecordVersion, Type: "sample", Interval: 60, Boot: s.Boot, Sample: s, State: state})
	if err != nil {
		t.Fatal(err)
	}
	decode := func(fields string) (Record, bool) {
		data := line
		if fields != "" {
			data = []byte("{" + fields + "," + string(line[1:]))
		}
		var r Record
		err := json.Unmarshal(data, &r)
		return r, err == nil && validRecord(r)
	}
	if r, ok := decode(""); !ok || r.LossMaxGap != nil || r.LossScopes != nil {
		t.Fatal("legacy record changed or rejected")
	}
	r, ok := decode(`"loss_max_gap_ns":60000000000,"loss_scopes":[{"kind":"cache","gap":"timeout"},{"kind":"build","device":7,"stamp":"0123456789abcdef","bytes":0}]`)
	if !ok || r.LossMaxGap == nil || *r.LossMaxGap != time.Minute || len(r.LossScopes) != 2 ||
		r.LossScopes[0].Gap != "timeout" || r.LossScopes[1].Bytes == nil || *r.LossScopes[1].Bytes != 0 {
		t.Fatal("lost recorded evidence")
	}
	for _, fields := range []string{
		`"loss_max_gap_ns":null`,
		`"loss_max_gap_ns":60000000000,"loss_max_gap_ns":60000000000`,
		`"loss_max_gap_ns":60000000000,"LOSS_MAX_GAP_NS":30000000000`,
		`"loss_scopes":null`,
		`"loss_scopes":[],"loss_scopes":[]`,
		`"loss_scopes":[null]`,
		`"loss_scopes":[{"kind":"cache","gap":"timeout","extra":1}]`,
		`"loss_scopes":[{"kind":"cache","gap":"timeout","bytes":null}]`,
		`"loss_scopes":[{"kind":"cache","gap":"timeout","device":0}]`,
		`"loss_scopes":[{"kind":"cache","gap":"timeout","stamp":""}]`,
		`"loss_scopes":[{"kind":"cache","gap":"timeout","gap":"incomplete"}]`,
		`"loss_scopes":[{"kind":"build","kind":"cache","gap":"timeout"}]`,
		`"loss_scopes":[{"kind":"cache","device":7,"stamp":"0123456789abcdef","bytes":0,"bytes":1}]`,
		`"loss_scopes":[{"kind":"cache","device":7,"stamp":"0123456789abcdef","bytes":0,"gap":null}]`,
	} {
		if _, ok := decode(fields); ok {
			t.Errorf("accepted %s", fields)
		}
	}
}

func TestLossIntermediateGaps(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(2, 3<<30)
	n := int64(1 << 30)
	a.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
	b.LossScopes = []LossScope{a.LossScopes[0]}
	b.LossScopes[0].Bytes = &n
	mid := lossSample(1, 1<<30)
	mid.LossScopes = []LossScope{{Kind: "cache", Gap: "timeout"}}
	got := rapidLoss(b, []Sample{a, mid}, alert.Params{MaxGap: time.Minute})
	if len(got) != 1 || !strings.Contains(strings.Join(got[0].Gaps, " "), "scope 1 (cache) intermediate timeout") ||
		!strings.Contains(got[0].Interpretation, "Scope 1 persistence is unknown") ||
		len(got[0].Changes) != 1 || got[0].Changes[0].Delta != n || got[0].Unattributed != 2<<30 {
		t.Fatalf("incomplete series: %+v", got)
	}

	// A failure after the first unreadable sample still matters, even
	// for a scope present only between the two endpoints.
	hist := []Sample{a, mid}
	mid.LossScopes = []LossScope{{Kind: "cache", Gap: "disabled_after_timeout"}, {Kind: "build", Gap: "incomplete"}}
	for range 100 {
		hist = append(hist, mid)
	}
	r := explainLoss(hist, b, 7, 3<<30)
	gaps := strings.Join(r.Gaps, " ")
	for _, want := range []string{"scope 1 (cache) intermediate timeout", "scope 1 (cache) intermediate disabled_after_timeout", "scope 2 (build) intermediate incomplete"} {
		if strings.Count(gaps, want) != 1 {
			t.Errorf("wanted %q once in %v", want, r.Gaps)
		}
	}
	if len(r.Gaps) > 6 {
		t.Fatalf("repeated gaps: %v", r.Gaps)
	}
}

func TestLossIntermediateOnlyChanges(t *testing.T) {
	a, first := lossSample(0, 0), lossSample(1, 1<<30)
	second, b := lossSample(2, 2<<30), lossSample(3, 3<<30)
	first.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
	second.LossScopes = []LossScope{{Kind: "build", Device: 8, Stamp: "1123456789abcdef", Bytes: new(int64)}}

	got := rapidLoss(b, []Sample{a, first, second}, alert.Params{MaxGap: time.Minute})
	if len(got) != 1 || len(got[0].Changes) != 0 || got[0].CreditScope != 0 || got[0].Unattributed != 3<<30 {
		t.Fatalf("unexpected attribution: %+v", got)
	}
	gaps := strings.Join(got[0].Gaps, "\n")
	for _, reason := range []string{"only", "kind changed from cache to build", "identity changed", "device changed"} {
		if strings.Count(gaps, "scope 1 intermediate "+reason) != 1 {
			t.Errorf("want %q once in %v", reason, got[0].Gaps)
		}
	}
}

func TestLossIntermediateEvidence(t *testing.T) {
	a, mid, b := lossSample(0, 0), lossSample(1, 1<<30), lossSample(2, 3<<30)
	for i, s := range []*Sample{&a, &mid, &b} {
		n := int64(i) << 29
		s.LossScopes = []LossScope{{Kind: "cache", Device: 7, Stamp: "0123456789abcdef", Bytes: &n}}
	}
	mid.Swap.Used = Missing("private fixture detail")
	mid.LossScopes[0].Stamp = "1123456789abcdef"
	got := rapidLoss(b, []Sample{a, mid}, alert.Params{MaxGap: time.Minute})
	if len(got) != 1 || got[0].SwapDelta == nil || len(got[0].Changes) != 1 || got[0].Unattributed != 2<<30 ||
		!strings.Contains(got[0].Interpretation, "Host swap use persistence is unknown") ||
		!strings.Contains(got[0].Interpretation, "Scope 1 persistence is unknown") {
		t.Fatalf("endpoint evidence: %+v", got)
	}
	check := func(r LossReport, reasons ...string) {
		t.Helper()
		counts := make(map[string]int)
		for _, gap := range r.Gaps {
			counts[gap]++
		}
		if len(r.Gaps) != len(reasons)+1 || counts["no matching sampled agent identities"] != 1 {
			t.Errorf("unexpected gaps: %v", r.Gaps)
		}
		for _, reason := range reasons {
			if counts[reason] != 1 {
				t.Errorf("want %q once in %v", reason, r.Gaps)
			}
		}
	}
	const swap = "intermediate host swap use unavailable"
	const identity = "scope 1 intermediate identity changed"
	check(got[0], swap, identity)

	hist := []Sample{a}
	for range 100 {
		for _, scopes := range [][]LossScope{
			nil,
			{{Kind: "build", Gap: "budget_exhausted"}},
			mid.LossScopes,
			{{Kind: "cache", Device: 8, Stamp: a.LossScopes[0].Stamp, Bytes: new(int64)}},
			{a.LossScopes[0], a.LossScopes[0]},
		} {
			s := mid
			s.LossScopes = scopes
			hist = append(hist, s)
		}
	}
	check(explainLoss(hist, b, 7, 3<<30), swap, identity,
		"scope 1 intermediate missing", "scope 1 intermediate kind changed from cache to build",
		"scope 1 (build) intermediate budget_exhausted", "scope 1 intermediate device changed",
		"scope 2 intermediate only")
}

func TestLossFlushRecovery(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	// Device 8 has already alerted when device 7 crosses.
	sample := func(i int) Sample {
		s := lossSample(i, int64(i/2)*3<<30)
		other := lossSample(i, int64(min(i, 1))*3<<30).Filesystems[0]
		other.Key, other.Device = "second", 8
		s.Filesystems = append(s.Filesystems, other)
		return s
	}
	for i := range 2 {
		got := r.Record(sample(i), fixed(nil))
		if !got.Recorded || len(got.View.LossAlerts) != i {
			t.Fatalf("setup %d: %+v", i, got)
		}
	}
	// Model a failed flush after the entire line became readable.
	fail := func(st *history.Store, series byte, at time.Time, line []byte) error {
		if err := st.Append(series, at, line); err != nil {
			t.Fatal(err)
		}
		return errors.New("flush failed")
	}
	for _, i := range []int{2, 3} {
		got := r.recordWithGrowth(sample(i), nil, fixed(nil), fail)
		if got.Recorded || got.View != nil || got.Reason != "flush failed" {
			t.Fatalf("failed append %d: %+v", i, got)
		}
		if len(got.VisibleLoss) != 3-i || i == 2 && (got.VisibleLoss[0].Device != 7 || got.VisibleLoss[0].Lost != 3<<30 || !got.VisibleLoss[0].End.Equal(sample(i).Time)) {
			t.Fatalf("wrong delivery %+v", got.VisibleLoss)
		}
	}
	// A subsequent failure before writing cannot repeat a delivery.
	noWrite := func(*history.Store, byte, time.Time, []byte) error { return errors.New("write failed") }
	if got := r.recordWithGrowth(sample(4), nil, fixed(nil), noWrite); got.Recorded || got.Reason != "write failed" {
		t.Fatal("unexpected write result")
	}
	got := r.Record(sample(5), fixed(nil))
	if !got.Recorded || len(got.View.LossAlerts) != 0 {
		t.Fatal("repeated a visible delivery")
	}
	if next := recorder(d).Record(sample(6), fixed(nil)); !next.Recorded || len(next.View.LossAlerts) != 0 {
		t.Fatal("successful delivery did not deduplicate on restart")
	}
}

func TestLossAmbiguousHistory(t *testing.T) {
	a, b := lossSample(0, 0), lossSample(1, 3<<30)
	line, err := json.Marshal(Record{V: RecordVersion, Type: "sample", Boot: a.Boot, Sample: a, Interval: 60,
		State: alert.State{Time: a.Time, Boot: a.Boot, Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, key, prefix string }{
		{"raw UTF-8", `"sample":`, "\"extra\":\"\xff\","},
		{"high surrogate", `"sample":`, `"extra":"\uD800",`},
		{"low surrogate", `"sample":`, `"\udfff":0,`},
		{"two high surrogates", `"sample":`, `"extra":"\ud800\ud801",`},
		{"device", `"device":7`, `"device":8,`},
		{"escaped", `"device":7`, `"d\u0065vice":8,`},
		{"case", `"device":7`, `"DEVICE":7,`},
		{"scope", `"sample":`, `"loss_scopes":[{"kind":"cache","stamp":"0123456789abcdef","device":8,"D\u0045VICE":7,"bytes":1}],`},
		{"null", `"device":7`, `"device":null,`},
		{"key", `"device":7`, `"KEY":"other",`},
		{"sample", `"sample":`, `"SAMPLE":{"filesystems":[]},`},
		{"filesystems", `"filesystems":`, `"file\u017fystems":[],`},
		{"available", `"device":7,`, `"available":{"value":0,"availability":"ok"},`},
		{"value", `"value":429496729600`, `"VALUE":0,`},
		{"interval", `"interval":60`, `"Interval":20,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(string(line), tc.key, tc.prefix+tc.key, 1)
			if bad == string(line) {
				t.Fatal("fixture unchanged")
			}
			d := privateState(t)
			st, err := history.OpenForWrite(d.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if err := st.Append(history.SeriesSample, a.Time, []byte(bad)); err != nil {
				t.Fatal(err)
			}
			h := LoadHistory(st, a.Time, b.Time)
			res := recorder(d).Record(b, fixed(nil))
			if h.Skipped != 1 || h.Latest != nil || res.Recorded || res.View != nil {
				var alerts []LossReport
				if res.View != nil {
					alerts = res.View.LossAlerts
				}
				t.Fatalf("skipped=%d recorded=%v alerts=%d", h.Skipped, res.Recorded, len(alerts))
			}
		})
	}
}

func TestLossFilesystemDeviceField(t *testing.T) {
	for _, data := range []string{
		`{"device":null}`, `{"device":8,"device":7}`, `{"device":8,"D\u0045VICE":7}`,
	} {
		var fs Filesystem
		if err := json.Unmarshal([]byte(data), &fs); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestLossRetryNeedsCurrentCrossing(t *testing.T) {
	for _, drop := range []int64{lossLimit, 4 << 30} {
		d := privateState(t)
		r := recorder(d)
		if got := r.Record(lossSample(0, 0), fixed(nil)); !got.Recorded {
			t.Fatal(got.Reason)
		}
		failedLossAppend(t, r, lossSample(1, 3<<30), false)
		got := recorder(d).Record(lossSample(2, drop), fixed(nil))
		if !got.Recorded || len(got.View.LossAlerts) > 1 || (len(got.View.LossAlerts) == 1) != (drop > lossLimit) {
			t.Fatalf("drop %d: %+v", drop, got)
		}
		if drop > lossLimit && got.View.LossAlerts[0].Lost != uint64(drop) {
			t.Fatal("replayed stale evidence")
		}
		if next := r.Record(lossSample(3, drop), fixed(nil)); !next.Recorded || len(next.View.LossAlerts) != 0 {
			t.Fatal("repeated a delivered or resolved crossing")
		}
	}
}

func TestLossDistinctSubjectKeys(t *testing.T) {
	var r Record
	if err := json.Unmarshal([]byte(`{"state":{"subjects":{"filesystem:A":{},"filesystem:a":{}}}}`), &r); err != nil || len(r.State.Subjects) != 2 {
		t.Fatalf("case-sensitive subject names lost: %v", err)
	}
}

func TestLossValidUnicode(t *testing.T) {
	var r Record
	if err := json.Unmarshal([]byte(`{"boot":"\ud83D\uDE00\\udfff�\ufffd"}`), &r); err != nil || r.Boot != `😀\udfff��` {
		t.Fatalf("valid escapes changed: %q %v", r.Boot, err)
	}
}

func TestLossInvalidGrowthUnicode(t *testing.T) {
	d := privateState(t)
	st, err := history.OpenForWrite(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := lossSample(0, 0)
	line, err := json.Marshal(GrowthRecord{V: RecordVersion, Type: "growth", Time: s.Time, Label: "marker", Def: "0123456789abcdef", Status: GrowthAbsent})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\xff", `\uD800`} {
		if err := st.Append(history.SeriesGrowth, s.Time, []byte(strings.Replace(string(line), "marker", bad, 1))); err != nil {
			t.Fatal(err)
		}
	}
	if h := LoadHistory(st, s.Time, s.Time); h.Skipped != 2 || len(h.Growth) != 0 || recorder(d).Record(s, fixed(nil)).Recorded {
		t.Fatal("accepted malformed growth history")
	}
}

func TestLossLiveKinds(t *testing.T) {
	for _, kind := range []string{"worktree", "temp"} {
		t.Run(kind, func(t *testing.T) {
			d := privateState(t)
			for i, drop := range []int64{0, 1 << 30, 3 << 30} {
				s := lossSample(i, drop)
				n := int64(i * 4096)
				s.LossScopes = []LossScope{
					{Kind: kind, Device: 7, Stamp: "0123456789abcdef", Bytes: &n},
					{Kind: "cache", Gap: "timeout"},
				}
				if i == 2 {
					s.LossScopes[1].Kind = kind
					s.LossScopes = append(s.LossScopes, LossScope{Kind: kind, Gap: "incomplete"})
				}
				res := recorder(d).Record(s, fixed(nil))
				if !res.Recorded {
					t.Fatal(res.Reason)
				}
				if i < 2 {
					continue
				}
				if len(res.View.LossAlerts) != 1 {
					t.Fatal(res.View.LossAlerts)
				}
				a := res.View.LossAlerts[0]
				if len(a.Changes) != 1 || a.Changes[0] != (LossChange{1, kind, 8192}) || a.CreditScope != 1 {
					t.Fatal(a)
				}
				gaps := strings.Join(a.Gaps, " ")
				if strings.Contains(gaps, "scope 1 ") {
					t.Fatal("spurious gap for stable scope", a.Gaps)
				}
				for _, want := range []string{
					"scope 2 (" + kind + ") current timeout",
					"scope 2 changed from cache to " + kind,
					"scope 2 intermediate kind changed from cache to " + kind,
					"scope 3 (" + kind + ") missing at baseline",
				} {
					if !strings.Contains(gaps, want) {
						t.Fatalf("want %q, got %v", want, a.Gaps)
					}
				}
			}
		})
	}
}

func TestLossHistoryRollbackToG(t *testing.T) {
	for _, kind := range []string{"temp", "worktree"} {
		t.Run("directory_to_"+kind, func(t *testing.T) {
			d := privateState(t)
			a, b := lossSample(0, 0), lossSample(1, 3<<30)
			growth := int64(4096)
			a.LossScopes = []LossScope{{Kind: "directory", Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}}
			b.LossScopes = []LossScope{{Kind: kind, Device: 7, Stamp: "0123456789abcdef", Bytes: &growth}}
			if res := recorder(d).Record(a, fixed(nil)); !res.Recorded {
				t.Fatal(res.Reason)
			}
			res := recorder(d).Record(b, fixed(nil))
			if !res.Recorded || len(res.View.LossAlerts) != 1 {
				t.Fatal("missing crossing", res.Reason)
			}
			got := res.View.LossAlerts[0]
			if len(got.Changes) != 0 || got.CreditScope != 0 || got.Unattributed != got.Lost ||
				!strings.Contains(strings.Join(got.Gaps, " "), "scope 1 changed or on another device (baseline directory, current "+kind+")") {
				t.Fatal(got)
			}
		})
	}
	d := privateState(t)
	for i, kind := range []string{"temp", "worktree", "directory"} {
		s := lossSample(i, int64(i)*3<<30)
		s.LossScopes = []LossScope{{Kind: kind, Device: 7, Stamp: "0123456789abcdef", Bytes: new(int64)}, {Kind: kind, Gap: "timeout"}}
		res := recorder(d).Record(s, fixed(nil))
		if !res.Recorded || s.LossScopes[0].Kind != kind {
			t.Fatal(res.Reason, s.LossScopes)
		}
		if i == 1 && (len(res.View.LossAlerts) != 1 || len(res.View.LossAlerts[0].Changes) != 0) {
			t.Fatal("compared across classifications")
		}
	}
	st, err := history.Open(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	lines, err := st.Read(history.SeriesSample, at(0).Time)
	if err != nil || len(lines.Lines) != 3 {
		t.Fatal(err)
	}
	for _, line := range lines.Lines {
		var r Record
		if json.Unmarshal(line, &r) != nil || !validRecord(r) || len(r.LossScopes) != 2 {
			t.Fatal("invalid v1 record")
		}
		for _, scope := range r.LossScopes {
			// Frozen kind allowlist at 66f1ed1. LossScope.UnmarshalJSON
			// also rejects extra fields, including nested classifications.
			switch scope.Kind {
			case "directory", "cache", "build", "emulator", "project", "agent":
			default:
				t.Fatalf("G rejects %q", scope.Kind)
			}
		}
	}
}
