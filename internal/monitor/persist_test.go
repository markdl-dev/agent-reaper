package monitor

import (
	"testing"
	"time"
)

// cpuSample is a sample whose agent view holds the given pid→cores entries
// (all with start time start).
func cpuSample(at time.Time, start int64, cores map[int]float64) Sample {
	v := &AgentView{Avail: Avail}
	for pid, c := range cores {
		v.Entries = append(v.Entries, AgentEntry{Identity: AgentIdentity{PID: pid, StartUS: start}, CPUCores: Num(c)})
	}
	return Sample{Time: at, Boot: "b1", Agents: v}
}

func persistent(cur Sample, past []Sample) map[string]bool {
	out := map[string]bool{}
	for _, k := range PersistentHighCPU(cur, past, 90, 15*time.Minute, 5*time.Minute) {
		out[k] = true
	}
	return out
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func series(start int64, cores float64, every time.Duration, n int) []Sample {
	var out []Sample
	for i := n; i >= 1; i-- {
		out = append(out, cpuSample(t0.Add(-time.Duration(i)*every), start, map[int]float64{7: cores}))
	}
	return out
}

// FR-015: persistent only when recorded samples of the same identity span
// the persistence duration, each over the threshold, with no gap > max_gap.
func TestPersistentHighCPU(t *testing.T) {
	cur := cpuSample(t0, 1, map[int]float64{7: 1.5})
	key := AgentIdentity{PID: 7, StartUS: 1}.Key()
	if !persistent(cur, series(1, 0.95, 5*time.Minute, 3))[key] {
		t.Error("15 min of 5-min samples over the threshold: want persistent")
	}
	if persistent(cur, series(1, 0.95, 5*time.Minute, 2))[key] {
		t.Error("10 min span: not yet persistent")
	}
	if persistent(cur, series(1, 0.95, 5*time.Minute, 3))["8:1"] {
		t.Error("unrelated key reported")
	}
	// The current sample must itself be over the threshold.
	if persistent(cpuSample(t0, 1, map[int]float64{7: 0.5}), series(1, 0.95, 5*time.Minute, 3))[key] {
		t.Error("current sample below the threshold: not persistent")
	}
}

func TestPersistentHighCPUGapBreaks(t *testing.T) {
	cur := cpuSample(t0, 1, map[int]float64{7: 1.5})
	key := AgentIdentity{PID: 7, StartUS: 1}.Key()
	// 6-minute spacing exceeds the 5-minute maximum gap.
	if persistent(cur, series(1, 0.95, 6*time.Minute, 4))[key] {
		t.Error("gap > max_gap must break the streak")
	}
	// A sample whose agent view was unavailable is skipped, so the gap spans it.
	past := series(1, 0.95, 4*time.Minute, 5)
	past[3].Agents = &AgentView{Avail: Unavailable, Reason: "time budget"}
	if persistent(cur, past)[key] {
		t.Error("an unavailable agent view must not bridge a gap")
	}
}

func TestPersistentHighCPUPIDReuseResets(t *testing.T) {
	cur := cpuSample(t0, 2, map[int]float64{7: 1.5}) // same pid, new start time
	if persistent(cur, series(1, 0.95, 5*time.Minute, 3))[AgentIdentity{PID: 7, StartUS: 2}.Key()] {
		t.Error("PID reuse must reset persistence")
	}
}

// Absence from a recorded sample whose agent view was available counts as
// below the threshold.
func TestPersistentHighCPUAbsenceIsBelow(t *testing.T) {
	cur := cpuSample(t0, 1, map[int]float64{7: 1.5})
	past := series(1, 0.95, 5*time.Minute, 3)
	past[2] = cpuSample(past[2].Time, 1, map[int]float64{}) // the latest recorded sample lacks pid 7
	if persistent(cur, past)[AgentIdentity{PID: 7, StartUS: 1}.Key()] {
		t.Error("absent from an available view: below the threshold, streak broken")
	}
	past = series(1, 0.95, 5*time.Minute, 3)
	past[1] = cpuSample(past[1].Time, 1, map[int]float64{7: 0.2})
	if persistent(cur, past)[AgentIdentity{PID: 7, StartUS: 1}.Key()] {
		t.Error("a sample below the threshold breaks the streak")
	}
}

// Evaluate shows high_cpu as persistent_high_cpu once history supports it,
// raises a warning for flagged processes, and never changes the sample it was
// given.
func TestEvaluateAgentFlags(t *testing.T) {
	pol := agentPolicy()
	pol.Cleanup.RunawayCPUPercent = 90
	cur := cpuSample(t0, 1, map[int]float64{7: 1.5})
	cur.Agents.Entries[0].Flags = []string{FlagHighCPU}
	key := AgentIdentity{PID: 7, StartUS: 1}.Key()

	v := Evaluate(pol, cur, HistoryView{Available: true}, 0)
	e, _ := v.Sample.Agents.Entry(key)
	if len(e.Flags) != 1 || e.Flags[0] != FlagHighCPU {
		t.Errorf("no history: flags %v, want high_cpu", e.Flags)
	}
	if o, ok := byS(v.Observations)["agent:"+key]; ok && o.Cond.Warn {
		t.Error("plain high CPU must not warn")
	}

	v = Evaluate(pol, cur, HistoryView{Available: true, Samples: series(1, 0.95, 5*time.Minute, 3)}, 0)
	e, _ = v.Sample.Agents.Entry(key)
	if len(e.Flags) != 1 || e.Flags[0] != FlagPersistentHighCPU {
		t.Errorf("with history: flags %v, want persistent_high_cpu", e.Flags)
	}
	if o := byS(v.Observations)["agent:"+key]; !o.Cond.Warn {
		t.Errorf("persistent high CPU must warn: %+v", o)
	}
	if cur.Agents.Entries[0].Flags[0] != FlagHighCPU {
		t.Error("Evaluate modified the input sample")
	}
}

// Agent subjects are not host metrics: an unavailable agent view never makes
// the overall state unknown.
func TestObserveAgentsUnavailableNotHost(t *testing.T) {
	s := healthy()
	s.Agents = &AgentView{Avail: Unavailable, Reason: "time budget"}
	for _, o := range Observe(s, Derived{}, defaults(), 0.05) {
		if o.Subject == SubjAgents && o.Host {
			t.Error("agents subject must not be a host metric")
		}
	}
}
