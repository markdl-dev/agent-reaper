package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
)

// Each failed append may leave either a complete line or nothing. Close
// the fixture store so verification must use a fresh read-only handle.
func injectLossFailure(t *testing.T, r *Recorder, s Sample, landed bool) []LossReport {
	t.Helper()
	got := r.recordWithGrowth(s, nil, fixed(nil), func(st *history.Store, series byte, at time.Time, line []byte) error {
		if landed {
			if err := st.Append(series, at, line); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		return errors.New("injected failure")
	})
	if got.Recorded || got.View != nil || got.Reason != "injected failure" {
		t.Fatalf("failed write produced %+v", got)
	}
	return got.VisibleLoss
}

func failedLossAppend(t *testing.T, r *Recorder, s Sample, landed bool, want ...uint64) []LossReport {
	t.Helper()
	alerts := injectLossFailure(t, r, s, landed)
	if len(alerts) != len(want) {
		t.Fatalf("at %v got %+v, want %v", s.Time, alerts, want)
	}
	for i, a := range alerts {
		if a.Device != want[i] || !a.End.Equal(s.Time) || a.ID == "" {
			t.Fatalf("wrong failed-write delivery %+v", a)
		}
	}
	return alerts
}

func TestLossFailureSequences(t *testing.T) {
	// Exhaust all four-write histories. Device 8 has already alerted,
	// device 7 crosses first and device 9 joins it later.
	for mask := 0; mask < 16; mask++ {
		r := recorder(privateState(t))
		sample := func(i int) Sample {
			s := lossSample(i, 0)
			for j, start := range []int{2, 1, 3} {
				f := lossSample(i, 0).Filesystems[0]
				f.Key, f.Device = []string{"a", "b", "c"}[j], uint64(7+j)
				if i >= start {
					f.Available = Num(float64((400 - 2 - i) << 30))
				}
				if j == 0 {
					s.Filesystems[0] = f
				} else {
					s.Filesystems = append(s.Filesystems, f)
				}
			}
			return s
		}
		check := func(i int, want ...uint64) {
			t.Helper()
			got := r.Record(sample(i), fixed(nil))
			if !got.Recorded {
				t.Fatal(got.Reason)
			}
			alerts := got.View.LossAlerts
			if len(alerts) != len(want) {
				t.Errorf("landed %04b step %d: got %d alerts, want devices %v", mask, i, len(alerts), want)
				return
			}
			for j, a := range alerts {
				if a.Device != want[j] || !a.End.Equal(at(i).Time) || a.Lost != uint64(2+i)<<30 {
					t.Fatalf("step %d stale or duplicate alert %+v", i, a)
				}
			}
		}
		check(0)
		check(1, 8)
		pending := []uint64{7, 9}
		for i := range 4 {
			landed := mask&(1<<i) != 0
			n := 0
			if landed {
				n = len(pending)
				if i == 0 {
					n = 1
				}
			}
			alerts := failedLossAppend(t, r, sample(i+2), landed, pending[:n]...)
			for _, a := range alerts {
				if a.Lost != uint64(4+i)<<30 {
					t.Fatalf("stale alert %+v", a)
				}
			}
			pending = pending[n:]
		}
		check(6, pending...)
		check(7)
	}
}

func TestLossFailedRecoveryAndGap(t *testing.T) {
	for _, landed := range []bool{false, true} {
		r := recorder(privateState(t))
		check := func(minute int, drop int64, want int) {
			t.Helper()
			got := r.Record(lossSample(minute, drop<<30), fixed(nil))
			if !got.Recorded || len(got.View.LossAlerts) != want {
				t.Fatalf("landed=%v minute=%d want %d alerts: %+v", landed, minute, want, got.View)
			}
		}
		check(0, 0, 0)
		failedLossAppend(t, r, lossSample(1, 3<<30), true, 7)
		failedLossAppend(t, r, lossSample(2, lossLimit), landed)
		check(3, 2, 0)
		check(4, 4, 1)
		failedLossAppend(t, r, lossSample(5, 0), landed)
		check(6, 4, map[bool]int{true: 1}[landed])
		check(7, 0, 0)
		failedLossAppend(t, r, lossSample(8, 3<<30), true, 7)
		failedLossAppend(t, r, lossSample(9, 4<<30), false)
		check(15, 5, 0)
		check(16, 8, 1)
	}
}

func TestLossDuplicateFilesystemKeys(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		a, b := lossSample(0, 0), lossSample(1, 3<<30)
		a.Filesystems = append(a.Filesystems, b.Filesystems[0])
		if reverse {
			a.Filesystems[0], a.Filesystems[1] = a.Filesystems[1], a.Filesystems[0]
		}
		if validMetrics(a) || len(rapidLoss(b, []Sample{a}, alert.Params{})) != 0 {
			t.Errorf("trusted duplicate baseline reverse=%v", reverse)
		}
		current := a
		current.Time = b.Time
		if got := rapidLoss(current, []Sample{lossSample(0, 0)}, alert.Params{}); len(got) != 0 {
			t.Errorf("trusted duplicate current reading reverse=%v", reverse)
		}
		r := recorder(privateState(t))
		if got := r.Record(a, func(Sample, HistoryView) View {
			t.Error("ambiguous keys reached evaluator")
			return View{}
		}); got.Recorded || got.View != nil {
			t.Errorf("recorded duplicate reverse=%v", reverse)
		}
		line, err := json.Marshal(Record{
			V: RecordVersion, Type: "sample", Sample: a, Boot: a.Boot, Interval: 60,
			State: alert.State{Time: a.Time, Boot: a.Boot, Interval: time.Minute, Subjects: map[string]alert.SubjectState{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		d := privateState(t)
		st, err := history.OpenForWrite(d.Path)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.Append(history.SeriesSample, a.Time, line); err != nil {
			t.Fatal(err)
		}
		h := LoadHistory(st, a.Time, b.Time)
		res := recorder(d).Record(b, fixed(nil))
		if h.Skipped != 1 || h.Latest != nil || res.Recorded || res.View != nil {
			t.Errorf("loaded duplicate reverse=%v", reverse)
		}
		a.Filesystems[0].Key, a.Filesystems[1].Key = "A", "a"
		if !validMetrics(a) || !recorder(privateState(t)).Record(a, fixed(nil)).Recorded {
			t.Error("distinct alias keys rejected")
		}
	}
}

func TestLossCollectorDuplicateKeys(t *testing.T) {
	c := collector(darwinFake())
	c.Filesystems = []FSTarget{{Key: "a", Path: "one"}, {Key: "a", Path: "two"}, {Key: "A", Path: "three"}}
	s := c.Collect(t.Context())
	if len(s.Filesystems) != 3 || s.Filesystems[0].Available.OK() || s.Filesystems[1].Available.OK() || !s.Filesystems[2].Available.OK() || s.Overrun || validMetrics(s) {
		t.Fatal("collector confused duplicate keys with distinct targets or hung probes")
	}
}

func TestLossCollectorCapacityBeforeRounding(t *testing.T) {
	for _, info := range []FSInfo{
		{Dev: 7, Total: 1 << 55, Free: 1 << 54, Avail: 1<<54 + 1},
		{Dev: 7, Total: 1 << 54, Free: 1<<54 + 1, Avail: 400 << 30},
	} {
		c := collector(darwinFake())
		c.Src.Statfs = func(string) (FSInfo, error) { return info, nil }
		f := c.filesystem(FSTarget{Key: "a"})
		if f.Available.OK() || comparableVolume(f) {
			t.Errorf("accepted impossible counts %+v", info)
		}
	}
}

func TestLossKeyRoundTrip(t *testing.T) {
	s := lossSample(0, 0)
	f := s.Filesystems[0]
	s.Filesystems[0].Key = "\xff"
	f.Key = "\xfe"
	s.Filesystems = append(s.Filesystems, f)
	if validMetrics(s) {
		t.Error("invalid UTF-8 keys collapse into one key in JSON")
	}
}

// A failed recovery may rearm one device while another stays active.
// Only a visible recovery can rearm a previously delivered crossing.
func TestLossMixedDeviceRecovery(t *testing.T) {
	for _, landed := range []bool{false, true} {
		r := recorder(privateState(t))
		sample := func(i int, first, second int64) Sample {
			s := lossSample(i, first<<30)
			other := lossSample(i, second<<30).Filesystems[0]
			other.Device, other.Key = 8, "other"
			s.Filesystems = append(s.Filesystems, other)
			return s
		}
		check := func(s Sample, want ...uint64) {
			t.Helper()
			got := r.Record(s, fixed(nil))
			if !got.Recorded || len(got.View.LossAlerts) != len(want) {
				t.Fatalf("landed=%v at %v want %v, got %+v", landed, s.Time, want, got.View)
			}
			for i, dev := range want {
				if a := got.View.LossAlerts[i]; a.Device != dev || !a.End.Equal(s.Time) {
					t.Fatalf("wrong retry %+v", a)
				}
			}
		}
		check(sample(0, 0, 0))
		check(sample(1, 3, 0), 7)
		failedLossAppend(t, r, sample(2, 4, 3), true, 8)
		failedLossAppend(t, r, sample(3, 0, 4), landed)
		failedLossAppend(t, r, sample(4, 0, 0), false)
		failedLossAppend(t, r, sample(5, 5, 5), false)
		if landed {
			check(sample(6, 5, 5), 7)
		} else {
			check(sample(6, 5, 5))
		}
		check(sample(7, 6, 6))
	}
}

func TestLossTiedHistory(t *testing.T) {
	p := alert.Params{MaxGap: lossWindow}
	high, low := lossSample(1, 0), lossSample(1, 3<<30)
	low.Time = low.Time.In(time.FixedZone("fixture", 3600))
	next := lossSample(2, 3<<30)
	next.recordMaxGap = lossWindow
	for i, pair := range [][]Sample{{high, low}, {low, high}, {low, high, low}} {
		hist := append([]Sample{lossSample(0, 0)}, pair...)
		if got := rapidLoss(next, hist, p); len(got) != 0 {
			t.Errorf("order %d crossed a timestamp collision", i)
		}
		if gaps := lossGaps(next, hist, p); len(gaps) == 0 {
			t.Errorf("order %d missing baseline gap", i)
		}

		// Only the unique reading after the tie can establish a new peak.
		hist = append(hist, next)
		end := lossSample(3, 6<<30)
		got := rapidLoss(end, hist, p)
		if len(got) != 1 || !got[0].Start.Equal(next.Time) || got[0].Lost != 3<<30 {
			t.Errorf("order %d wrong peak or suppression: %+v", i, got)
		}
		end.recordMaxGap = lossWindow
		if got := rapidLoss(lossSample(4, 7<<30), append(hist, end), p); len(got) != 0 {
			t.Errorf("order %d repeated a valid newer crossing", i)
		}
	}
}

func TestLossAmbiguousAgentPermutations(t *testing.T) {
	a := AgentEntry{Identity: AgentIdentity{PID: 1, StartUS: 2, ExeHash: exeHash("fixture")}, Harness: "A"}
	b, distinct, empty := a, a, a
	b.Harness = "B"
	distinct.Identity.PID++
	empty.Harness = ""
	single := &AgentView{Avail: Avail, Entries: []AgentEntry{b, distinct}}
	repeated := &AgentView{Avail: Avail, Entries: []AgentEntry{b, distinct, b}}
	if got := matchingAgents(repeated, repeated); got != 2 {
		t.Fatalf("consistent identities should count once each, got %d", got)
	}
	for i, entries := range [][]AgentEntry{
		{a, distinct, b}, {b, distinct, a}, {b, a, distinct, b},
		{empty, b, distinct}, {b, empty, distinct},
	} {
		mixed := &AgentView{Avail: Avail, Entries: entries}
		for _, pair := range [][2]*AgentView{{mixed, single}, {single, mixed}, {mixed, mixed}} {
			if got := matchingAgents(pair[0], pair[1]); got != 1 {
				t.Errorf("order %d matched %d identities, want only the distinct agent", i, got)
			}
		}
	}
}

func TestLossInterleavedRecorders(t *testing.T) {
	for _, mode := range []string{"continuous", "missed", "landed", "rearmed", "absent"} {
		t.Run(mode, func(t *testing.T) {
			d := privateState(t)
			a, b := recorder(d), recorder(d)
			check := func(r *Recorder, i int, drop int64, want int) {
				t.Helper()
				s := lossSample(i, drop<<30)
				got := r.Record(s, fixed(nil))
				if !got.Recorded {
					t.Fatal(got.Reason)
				}
				alerts := got.View.LossAlerts
				if len(alerts) != want || want == 1 && (alerts[0].Lost != uint64(drop)<<30 || !alerts[0].End.Equal(s.Time)) {
					t.Fatalf("minute %d got %+v, want %d current alerts", i, alerts, want)
				}
			}
			check(a, 0, 0, 0)
			if mode == "absent" {
				failedLossAppend(t, a, lossSample(1, 3<<30), false)
				check(b, 2, 4, 1)
			} else {
				failedLossAppend(t, a, lossSample(1, 3<<30), true, 7)
				check(b, 2, 4, 0)
			}
			switch mode {
			case "rearmed":
				check(b, 3, 2, 0)
				check(b, 4, 5, 1)
			case "missed", "landed":
				failedLossAppend(t, a, lossSample(3, 5<<30), mode == "landed")
				failedLossAppend(t, a, lossSample(4, 6<<30), false)
			}
			check(b, 5, 7, 0)
			check(a, 6, 8, 0)
			check(a, 7, 9, 0)
		})
	}
}

// A stricter watcher cannot suppress the old crossing across a four-minute
// gap. Its new crossing from minute four must not be retried by A.
func TestLossInterleavedPolicyRearm(t *testing.T) {
	d := privateState(t)
	a, b := recorder(d), recorder(d)
	b.Params.MaxGap = time.Minute
	if got := a.Record(lossSample(0, 0), fixed(nil)); !got.Recorded {
		t.Fatal(got.Reason)
	}
	failedLossAppend(t, a, lossSample(4, 3<<30), true, 7)
	if got := b.Record(lossSample(5, 6<<30), fixed(nil)); !got.Recorded || len(got.View.LossAlerts) != 1 || got.View.LossAlerts[0].Lost != 3<<30 {
		t.Fatalf("missing new crossing: %+v", got.View)
	}
	if got := a.Record(lossSample(6, 7<<30), fixed(nil)); !got.Recorded || len(got.View.LossAlerts) != 0 {
		t.Fatalf("retried across policy break: %+v", got.View)
	}
}

func TestLossDeliveryAcrossWatchers(t *testing.T) {
	for _, mode := range []string{"aged_baseline", "same_timestamp"} {
		t.Run(mode, func(t *testing.T) {
			d := privateState(t)
			a, b := recorder(d), recorder(d)
			a.Window, b.Window = lossHistoryWindow, lossHistoryWindow
			var delivered []LossReport
			record := func(r *Recorder, minute, drop int) {
				t.Helper()
				got := r.Record(lossSample(minute, int64(drop)<<30), fixed(nil))
				if !got.Recorded {
					t.Fatal(got.Reason)
				}
				delivered = append(delivered, got.View.LossAlerts...)
			}
			record(a, 0, 0)
			landed := mode == "aged_baseline"
			delivered = append(delivered, injectLossFailure(t, a, lossSample(1, 3<<30), landed)...)
			want := uint64(3 << 30)
			if landed {
				for minute := 2; minute <= 30; minute++ {
					record(b, minute, 3*minute)
				}
				record(a, 31, 93)
			} else {
				record(b, 1, 4)
				record(a, 2, 5)
				want = 4 << 30
			}
			if len(delivered) != 1 || delivered[0].ID == "" || delivered[0].Device != 7 || delivered[0].Lost != want {
				t.Fatalf("got %d deliveries, want one for device 7 losing %d bytes", len(delivered), want)
			}
		})
	}
}

func TestLossClaimReadback(t *testing.T) {
	for _, mode := range []string{"different_id", "different_bytes", "duplicate", "damaged"} {
		t.Run(mode, func(t *testing.T) {
			r := recorder(privateState(t))
			if got := r.Record(lossSample(0, 0), fixed(nil)); !got.Recorded {
				t.Fatal(got.Reason)
			}
			got := r.recordWithGrowth(lossSample(1, 3<<30), nil, fixed(nil), func(st *history.Store, series byte, at time.Time, line []byte) error {
				write := func(data []byte) {
					if err := st.Append(series, at, data); err != nil {
						t.Fatal(err)
					}
				}
				switch mode {
				case "different_id":
					var rec Record
					if err := json.Unmarshal(line, &rec); err != nil || len(rec.LossClaims) != 1 {
						t.Fatalf("missing claim: %v", err)
					}
					id := rec.LossClaims[0].ID
					other := []byte(id)
					other[0] = '0'
					if id[0] == '0' {
						other[0] = '1'
					}
					write(bytes.Replace(line, []byte(id), other, 1))
				case "different_bytes":
					write(append([]byte(" "), line...))
				case "duplicate":
					write(line)
					write(line)
				case "damaged":
					write([]byte("{"))
					write(line)
				}
				return errors.New("write failed")
			})
			if got.Recorded || got.View != nil || got.Reason != "write failed" || len(got.VisibleLoss) != 0 {
				t.Fatalf("trusted an unverified claim: %+v", got)
			}
		})
	}
}

func TestLossClaimIdentity(t *testing.T) {
	d := privateState(t)
	seen := map[string]bool{}
	for i, drop := range []int64{0, 3, 0, 3} {
		s := lossSample(i, drop<<30)
		other := s.Filesystems[0]
		other.Key, other.Device = "second", 8
		s.Filesystems = append(s.Filesystems, other)
		got := recorder(d).Record(s, fixed(nil))
		if !got.Recorded || len(got.View.LossAlerts) != 2*(i%2) {
			t.Fatalf("step %d: %+v", i, got)
		}
		rec := *got.View.History.Latest
		if len(rec.LossClaims) != len(got.View.LossAlerts) {
			t.Fatal("claim count differs from delivery count")
		}
		for j, a := range got.View.LossAlerts {
			if seen[a.ID] || len(a.ID) != 32 || rec.LossClaims[j] != (LossClaim{Device: a.Device, ID: a.ID}) {
				t.Fatalf("duplicate or mismatched identity %+v", a)
			}
			seen[a.ID] = true
		}
		if i == 1 {
			first, second := rec.LossClaims[0], rec.LossClaims[1]
			for _, bad := range []LossClaim{{7, second.ID}, {8, first.ID}, {9, second.ID}, {8, "invalid"}} {
				rec.LossClaims[1] = bad
				if validRecord(rec) {
					t.Fatalf("accepted invalid claim %+v", bad)
				}
			}
		}
	}
}
