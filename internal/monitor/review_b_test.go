package monitor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// Records written by increment A carry no kernel_zone (and no agents); they
// stay valid, so upgrading never stops recording.
func TestPreKernelZoneRecordValid(t *testing.T) {
	s := healthy()
	st := alert.State{Time: s.Time, Boot: s.Boot, Interval: time.Minute, Subjects: map[string]alert.SubjectState{}}
	b, err := json.Marshal(Record{V: RecordVersion, Type: "sample", Interval: 60, Boot: s.Boot, Sample: s, Events: []alert.Event{}, State: st})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	delete(m["sample"].(map[string]any), "kernel_zone")
	b, _ = json.Marshal(m)
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if !validRecord(r) {
		t.Fatal("increment-A record without kernel_zone rejected")
	}
	// Any other metric without availability is still invalid.
	s.Load.M5 = Value{}
	if validMetrics(s) {
		t.Fatal("metric without availability accepted")
	}
}

func agentState(tier alert.Tier, at time.Time) HistoryView {
	st := alert.State{Time: at, Boot: "b", Subjects: map[string]alert.SubjectState{
		"agent:7:1": {Tier: tier, Readable: true, Since: at, ReportedTier: tier, ReportedAt: at},
	}}
	return HistoryView{Available: true, Latest: &Record{State: st}}
}

// A warned agent subject is not silently dropped: an unavailable view keeps
// its tier (unknown with the retained tier), and absence from an available
// view clears it only after clear_samples recoveries.
func TestAgentSubjectContinuity(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.ClearSamples = 2
	s := healthy()
	hv := agentState(alert.Warning, s.Time.Add(-time.Minute))

	s.Agents = &AgentView{Avail: Unavailable, Reason: "time budget"}
	v := Evaluate(pol, s, hv, time.Minute)
	got, ok := v.State.Subjects["agent:7:1"]
	if !ok || got.Tier != alert.Warning || got.Readable {
		t.Fatalf("unavailable view: %+v (present %v), want retained warning, unreadable", got, ok)
	}

	s.Agents = &AgentView{Avail: Avail}
	v = Evaluate(pol, s, hv, time.Minute)
	if got := v.State.Subjects["agent:7:1"]; got.Tier != alert.Warning || got.Recovery != 1 {
		t.Fatalf("first absent sample: %+v, want warning with one recovery", got)
	}

	// At ok, an absent subject is dropped.
	v = Evaluate(pol, s, agentState(alert.OK, s.Time.Add(-time.Minute)), time.Minute)
	if _, ok := v.State.Subjects["agent:7:1"]; ok {
		t.Fatal("an ok agent subject absent from the view was kept")
	}
}

// FR-017: a configured kernel-zone threshold on a platform without the
// counter stays not applicable (no observation, so no unknown state).
func TestKernelZoneNotApplicableWithThreshold(t *testing.T) {
	s := healthy()
	s.KernelZone.Count = NA("macOS only")
	th := defaults()
	cw := 10.0
	th.KernelZoneCountWarning = &cw
	if _, ok := byS(Observe(s, Derived{KernelZoneRate: NA("macOS only")}, th, 0.1))[SubjKernelZone]; ok {
		t.Fatal("kernel zone observed where it is not applicable")
	}
}

// FR-017: with a rate threshold configured and no rate history, a normal
// count does not make the subject ok; a count warning still wins.
func TestKernelZoneRateUnknownKeepsSubjectUnknown(t *testing.T) {
	s := healthy() // count 1000
	th := defaults()
	cw, rw := 5000.0, 100.0
	th.KernelZoneCountWarning, th.KernelZoneRateWarning = &cw, &rw
	d := Derived{KernelZoneRate: NoHistory("needs a recorded sample from this boot")}
	if o := byS(Observe(s, d, th, 0.1))[SubjKernelZone]; o.Readable {
		t.Fatalf("normal count with unknown rate = %+v, want unreadable", o)
	}
	s.KernelZone.Count = Num(9000)
	if o := byS(Observe(s, d, th, 0.1))[SubjKernelZone]; tier(o) != "warning" {
		t.Fatalf("count over its threshold with unknown rate = %+v, want warning", o)
	}
}

// Nothing is carried from stale alert state (another boot, or too old).
func TestAgentCarryIgnoresStaleState(t *testing.T) {
	pol := agentPolicy()
	s := healthy()
	s.Agents = &AgentView{Avail: Unavailable, Reason: "time budget"}
	v := Evaluate(pol, s, agentState(alert.Warning, s.Time.Add(-24*time.Hour)), time.Minute)
	if _, ok := v.State.Subjects["agent:7:1"]; ok || len(v.Transitions) != 0 && v.Transitions[0].Subject == "agent:7:1" {
		t.Fatalf("stale agent subject carried: %+v %+v", v.State.Subjects["agent:7:1"], v.Transitions)
	}
	for _, o := range v.Observations {
		if o.Subject == "agent:7:1" {
			t.Fatal("observation derived from stale state")
		}
	}
}

// An exec in place (same pid and start time, new executable) starts a new
// persistence streak.
func TestPersistenceRequiresSameExecutable(t *testing.T) {
	cur := cpuSample(t0, 1, map[int]float64{7: 1.5})
	cur.Agents.Entries[0].Identity.ExeHash = "new"
	past := series(1, 0.95, 5*time.Minute, 3)
	for i := range past {
		past[i].Agents.Entries[0].Identity.ExeHash = "old"
	}
	if persistent(cur, past)[AgentIdentity{PID: 7, StartUS: 1}.Key()] {
		t.Fatal("persistence carried across an exec in place")
	}
	for i := range past {
		past[i].Agents.Entries[0].Identity.ExeHash = "new"
	}
	if !persistent(cur, past)[AgentIdentity{PID: 7, StartUS: 1}.Key()] {
		t.Fatal("same executable: want persistent")
	}
}

// An idle orphan candidate over a threshold is planned as an orphan by F02,
// so it gets no --runaway command; only an activity-blocked one does.
func TestIdleOrphanNoRunawaySuggestion(t *testing.T) {
	v := BuildAgentView(context.Background(), agentSnapshot(orphanWorker(101, 500, 0)), agentPolicy(), noFiles)
	e := entry(t, v, 101)
	if e.Candidate != CandidateNone || e.Suggestion != "" || !strings.Contains(e.CandidateReason, "orphans category") {
		t.Fatalf("idle orphan: %+v", e)
	}
}

// Only recognized harnesses are in the view: an operator-protected,
// otherwise unrecognized process is not totalled as harness "none".
func TestViewExcludesUnrecognizedHarness(t *testing.T) {
	pol := agentPolicy()
	pol.Protect = append(pol.Protect, policy.Rule{Name: "custom", Reason: "mine", Executable: "/opt/custom/daemon"})
	d := fakeProc(400, 1, "/opt/custom/daemon", []string{"daemon"}, 500, 0)
	v := BuildAgentView(context.Background(), agentSnapshot(d), pol, noFiles)
	for _, h := range v.Harnesses {
		if h.Harness == "none" {
			t.Fatalf("harness none totalled: %+v", v.Harnesses)
		}
	}
	for _, e := range v.Entries {
		if e.Identity.PID == 400 {
			t.Fatalf("unrecognized process listed: %+v", e)
		}
	}
}

// FR-011/FR-017: an unreadable kernel-zone counter is unknown even without a
// threshold, so the host availability subject is unreadable.
func TestKernelZoneUnavailableCountsForAvailability(t *testing.T) {
	s := healthy()
	s.KernelZone.Count = Missing("zprint: permission denied")
	o := byS(Observe(s, Derived{}, defaults(), 0.1))[SubjHostMetrics]
	if o.Readable || !strings.Contains(o.Reason, "kernel_zone.count") {
		t.Fatalf("host.metrics = %+v, want unreadable naming kernel_zone.count", o)
	}
	s.KernelZone.Count = NA("macOS only")
	if o := byS(Observe(s, Derived{}, defaults(), 0.1))[SubjHostMetrics]; !o.Readable {
		t.Fatalf("not applicable counter made host metrics unreadable: %+v", o)
	}
}

// A pid reused between the snapshot and the open-file count never has the
// replacement's count attributed to the old identity.
func TestOpenFilesRevalidatesIdentity(t *testing.T) {
	p := orphanWorker(101, 10, 0)
	q := orphanWorker(102, 10, 0)
	files := func(context.Context, []int) map[int]int { return map[int]int{101: 500, 102: 500} }
	ident := func(pid int) (*proc.LiveIdentity, error) {
		start := p.StartTime
		if pid == 101 {
			start = start.Add(time.Second) // reused pid: a new start time
		}
		return &proc.LiveIdentity{PID: pid, UID: 501, StartTime: start, Exe: p.Executable}, nil
	}
	v := BuildAgentViewChecked(context.Background(), agentSnapshot(p, q), agentPolicy(), files, ident)
	if e := entry(t, v, 101); e.OpenFiles.OK() || hasFlag(e, FlagOpenFiles) {
		t.Fatalf("reused pid kept the count: %+v", e)
	}
	if e := entry(t, v, 102); !e.OpenFiles.OK() || e.OpenFiles.Num != 500 || !hasFlag(e, FlagOpenFiles) {
		t.Fatalf("unchanged process lost its count: %+v", e)
	}
}

// A listed, unflagged process whose threshold input is unreadable does not
// recover a previous warning; with readings it recovers as usual.
func TestAgentWarningHeldWhileInputUnreadable(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.ClearSamples = 1
	s := healthy()
	s.Agents = &AgentView{Avail: Avail, Entries: []AgentEntry{{Identity: AgentIdentity{PID: 7, StartUS: 1}, Harness: "claude-code",
		RSS: Num(1), CPUCores: Num(0), OpenFiles: Missing("open-file count unreadable")}}}
	hv := agentState(alert.Warning, s.Time.Add(-time.Minute))
	v := Evaluate(pol, s, hv, time.Minute)
	if st := v.State.Subjects["agent:7:1"]; st.Tier != alert.Warning || st.Readable {
		t.Fatalf("unreadable input: %+v, want retained warning, unreadable", st)
	}
	s.Agents.Entries[0].OpenFiles = Num(3)
	v = Evaluate(pol, s, hv, time.Minute)
	if st := v.State.Subjects["agent:7:1"]; st.Tier != alert.OK {
		t.Fatalf("readable below threshold: %+v, want recovered", st)
	}
	// A subject that was never warned is not made unreadable (no noise).
	s.Agents.Entries[0].OpenFiles = Missing(NotMeasured)
	v = Evaluate(pol, s, HistoryView{Available: true}, time.Minute)
	if st := v.State.Subjects["agent:7:1"]; !st.Readable {
		t.Fatalf("new subject made unreadable: %+v", st)
	}
}

// A warned process that is still running but unlisted with missing readings
// stays unknown; an unlisted process with readings (or one that exited)
// recovers.
func TestUnlistedUnreadableAgentStaysUnknown(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.ClearSamples = 1
	s := healthy()
	hv := agentState(alert.Warning, s.Time.Add(-time.Minute))
	s.Agents = &AgentView{Avail: Avail, Unread: map[string]string{"7:1": "unavailable rss: RSS unreadable"}}
	v := Evaluate(pol, s, hv, time.Minute)
	if st := v.State.Subjects["agent:7:1"]; st.Tier != alert.Warning || st.Readable {
		t.Fatalf("unlisted unreadable: %+v, want retained warning, unreadable", st)
	}
	s.Agents = &AgentView{Avail: Avail}
	v = Evaluate(pol, s, hv, time.Minute)
	if st, ok := v.State.Subjects["agent:7:1"]; ok && st.Tier != alert.OK {
		t.Fatalf("unlisted with no missing readings: %+v, want recovered", st)
	}
}

// BuildAgentView records unlisted processes with missing readings (display-
// only, never encoded).
func TestBuildAgentViewUnread(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.Top = 1
	big := orphanWorker(101, 50, 0)
	noRSS := orphanWorker(102, 10, 0)
	noRSS.RSSKiB = nil
	v := BuildAgentView(context.Background(), agentSnapshot(big, noRSS), pol, func(context.Context, []int) map[int]int { return map[int]int{101: 1, 102: 1} })
	k := AgentIdentity{PID: 102, StartUS: noRSS.StartTime.UnixMicro()}.Key()
	if _, listed := v.Entry(k); listed {
		t.Fatal("102 should not be listed (top 1 is the larger process)")
	}
	if !strings.Contains(v.Unread[k], "rss") {
		t.Fatalf("unread = %v, want %s with rss", v.Unread, k)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "rss: RSS unreadable") {
		t.Fatalf("Unread encoded: %s", b)
	}
}
