package plan

import (
	"context"
	"strings"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

const runawayPolicy = "[cleanup.runaway]\nrss_mib = 100\ncpu_percent = 80.0\nopen_files = 50\n"

func withRSS(p *proc.Process, kib int64) *proc.Process { p.RSSKiB = &kib; return p }

func hog(pid int) *proc.Process { return withRSS(withCPU(orphanMCP(pid), 30), 200*1024) } // busy, 200 MiB

func runawayIn(r *Result, pid int) *RunawayCandidate {
	for i := range r.Runaway {
		if r.Runaway[i].PID == pid {
			return &r.Runaway[i]
		}
	}
	return nil
}

func TestRunawayRequiresSelection(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{hog(100)} }
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	r := build(t, newBuilder(p, gen), Request{})
	rc := runawayIn(r, 100)
	if rc == nil || rc.Selected || len(rc.Measurements) != 2 {
		t.Fatalf("runaway candidate = %+v", rc)
	}
	for _, m := range rc.Measurements {
		if len(m.Exceeded) == 0 || !strings.Contains(strings.Join(m.Exceeded, ","), "rss") {
			t.Errorf("measurement = %+v", m)
		}
	}
	if r.Plan != nil {
		t.Fatal("runaway planned without explicit selection")
	}
	r = build(t, newBuilder(p, gen), Request{Runaway: []int{100}})
	if r.Plan == nil || len(r.Plan.Trees) != 1 || !r.Plan.Trees[0].Runaway || r.Plan.Trees[0].Category != "runaways" ||
		len(r.Plan.Trees[0].Measurements) != 2 {
		t.Fatalf("selected runaway plan = %+v", r.Plan)
	}
	if rc := runawayIn(r, 100); rc == nil || !rc.Selected {
		t.Fatalf("selected flag = %+v", rc)
	}
}

func TestRunawayMustExceedInEverySample(t *testing.T) {
	gen := func(i int) []*proc.Process {
		if i == 0 {
			return []*proc.Process{withRSS(withCPU(orphanMCP(100), 30), 10*1024)} // below in sample 1
		}
		return []*proc.Process{hog(100)}
	}
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	r := build(t, newBuilder(p, gen), Request{Runaway: []int{100}})
	if r.Plan != nil || (runawayIn(r, 100) != nil && runawayIn(r, 100).Selected) {
		t.Fatal("process below threshold in one sample was planned")
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "threshold") {
		t.Fatalf("selected non-runaway must be explained: %+v", c)
	}
}

func TestRunawayOpenFilesUnobservableIsMissingEvidence(t *testing.T) {
	gen := func(int) []*proc.Process {
		return []*proc.Process{withRSS(withCPU(orphanMCP(100), 30), 10*1024)} // only open files could qualify
	}
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	b := newBuilder(p, gen)
	b.OpenFiles = func(context.Context, []int) map[int]int { return map[int]int{} } // unobservable
	r := build(t, b, Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("unobservable criterion counted toward the threshold")
	}
	b.OpenFiles = func(context.Context, []int) map[int]int { return map[int]int{100: 500} }
	r = build(t, newBuilderWith(b, gen), Request{Runaway: []int{100}})
	if r.Plan == nil {
		t.Fatalf("observable open files over threshold not planned; excluded=%+v", r.Excluded)
	}
	m := r.Plan.Trees[0].Measurements[0]
	if m.OpenFiles == nil || *m.OpenFiles != 500 || !strings.Contains(strings.Join(m.Exceeded, ","), "open files") {
		t.Fatalf("measurement = %+v", m)
	}
}

func newBuilderWith(b *Builder, gen func(int) []*proc.Process) *Builder {
	c := *b
	c.Collector = &seqCollector{gen: gen}
	return &c
}

// FR-015: a protected process over a threshold is reported with a suggestion
// to use the owning harness's controls and is never targeted.
func TestProtectedRunawayRefused(t *testing.T) {
	gen := func(int) []*proc.Process {
		sess := proc.FakeProcess(200, 8999, 501, "/Users/u/.local/bin/claude", []string{"claude"})
		mcp := withRSS(withCPU(proc.FakeProcess(201, 200, 501, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"}), 50), 900*1024)
		return []*proc.Process{sess, mcp}
	}
	p := pol(t, runawayPolicy+modes("apply", "orphans", "runaways"))
	for _, req := range []Request{{}, {Runaway: []int{201}}} {
		r := build(t, newBuilder(p, gen), req)
		if r.Plan != nil {
			t.Fatalf("%+v: protected runaway planned", req)
		}
		c := excluded(r, 201)
		if c == nil || c.Verdict != taxonomy.VerdictProtected || !strings.Contains(c.Reason, "claude-code") || !strings.Contains(c.Reason, "own controls") {
			t.Fatalf("%+v: protected runaway report = %+v", req, c)
		}
	}
}

func TestRunawayCategoryGating(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{hog(100)} }
	// runaways in report mode: listed, never planned even when selected.
	r := build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans")), gen), Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("runaway planned while runaways category is report")
	}
	// runaways in plan mode but the member's own category (orphans) report.
	r = build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "runaways")), gen), Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("runaway planned while the member's own category is report")
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "orphans") {
		t.Fatalf("member category block not explained: %+v", c)
	}
}

// Runaway descendants may be busy but must meet every other FR-010 condition.
func TestRunawayDescendants(t *testing.T) {
	gen := func(int) []*proc.Process {
		c := withCPU(child(101, 100, "/bin/sh"), 60)
		return []*proc.Process{hog(100), c}
	}
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	r := build(t, newBuilder(p, gen), Request{Runaway: []int{100}})
	if r.Plan == nil || len(r.Plan.Trees[0].Members) != 2 {
		t.Fatalf("busy descendant must be allowed in a runaway tree: plan=%+v excluded=%+v", r.Plan, r.Excluded)
	}
	gen2 := func(int) []*proc.Process {
		c := withCPU(child(101, 100, "/bin/sh"), 60)
		c.HasTTY = true
		return []*proc.Process{hog(100), c}
	}
	r = build(t, newBuilder(p, gen2), Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("runaway tree with a tty descendant planned")
	}
}

// Pass-1 finding: a root idle in one sample but over the open-file threshold
// in every sample must be measured in every sample (counts are requested for
// it even when idle).
func TestRunawayOpenFilesCountedInIdleSamples(t *testing.T) {
	gen := func(i int) []*proc.Process {
		p := withRSS(orphanMCP(100), 10*1024) // below rss; cpu below threshold either way
		if i == 1 {
			withCPU(p, 30)
		}
		return []*proc.Process{p}
	}
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	b := newBuilder(p, gen)
	b.OpenFiles = func(_ context.Context, pids []int) map[int]int {
		out := map[int]int{}
		for _, pid := range pids { // counts only for pids actually requested
			if pid == 100 {
				out[pid] = 500
			}
		}
		return out
	}
	r := build(t, b, Request{Runaway: []int{100}})
	if r.Plan == nil || !r.Plan.Trees[0].Runaway {
		t.Fatalf("root over open-file threshold in every sample not planned: excluded=%+v", r.Excluded)
	}
	for i, m := range r.Plan.Trees[0].Measurements {
		if m.OpenFiles == nil || *m.OpenFiles != 500 {
			t.Errorf("sample %d open files = %v", i+1, m.OpenFiles)
		}
	}
}

// Pass-3 finding: different criteria in different samples do not make a
// sustained runaway (FR-013).
func TestRunawayRequiresSameCriterionEverySample(t *testing.T) {
	gen := func(i int) []*proc.Process {
		if i == 0 {
			return []*proc.Process{withRSS(withCPU(orphanMCP(100), 30), 200*1024)} // rss only
		}
		return []*proc.Process{withRSS(withCPU(orphanMCP(100), 95), 10*1024)} // cpu only
	}
	p := pol(t, runawayPolicy+modes("plan", "orphans", "runaways"))
	r := build(t, newBuilder(p, gen), Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("runaway with disjoint criteria per sample was planned")
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "no single runaway threshold") {
		t.Fatalf("exclusion = %+v", c)
	}
}

// Pass-4 finding: an off runaways category is not evaluated — no candidates,
// no open-file counting — and a selected pid is explained as off.
func TestRunawayOffNotEvaluated(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{hog(100)} }
	p := pol(t, runawayPolicy+modes("plan", "orphans")+modes("off", "runaways"))
	b := newBuilder(p, gen)
	calls := 0
	b.OpenFiles = func(context.Context, []int) map[int]int { calls++; return map[int]int{} }
	r := build(t, b, Request{})
	if len(r.Runaway) != 0 || calls != 0 {
		t.Fatalf("off runaways evaluated: candidates=%+v openfile calls=%d", r.Runaway, calls)
	}
	r = build(t, newBuilderWith(b, gen), Request{Runaway: []int{100}})
	if r.Plan != nil {
		t.Fatal("selected runaway planned while category off")
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "runaways is off") {
		t.Fatalf("selected pid explanation = %+v", c)
	}
}

// Pass-4 finding: a qualifying runaway candidate is not also listed as
// excluded.
func TestRunawayCandidateNotAlsoExcluded(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{hog(100)} }
	r := build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans", "runaways")), gen), Request{})
	if runawayIn(r, 100) == nil {
		t.Fatal("not a runaway candidate")
	}
	if c := excluded(r, 100); c != nil {
		t.Fatalf("runaway candidate also excluded: %+v", c)
	}
}

// Pass-6 findings: a protected runaway is reported only for a threshold
// exceeded in every sample, and open files are measured for protected workers.
func TestProtectedRunawaySustainedAndOpenFiles(t *testing.T) {
	sess := func() *proc.Process {
		return proc.FakeProcess(200, 8999, 501, "/Users/u/.local/bin/claude", []string{"claude"})
	}
	mcp := func(rssKiB int64) *proc.Process {
		return withRSS(proc.FakeProcess(201, 200, 501, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"}), rssKiB)
	}
	p := pol(t, runawayPolicy+modes("apply", "orphans", "runaways"))
	// Spike only in the final sample: not reported.
	spike := func(i int) []*proc.Process {
		if i == 1 {
			return []*proc.Process{sess(), mcp(900 * 1024)}
		}
		return []*proc.Process{sess(), mcp(10 * 1024)}
	}
	if c := excluded(build(t, newBuilder(p, spike), Request{}), 201); c != nil {
		t.Fatalf("single-sample spike reported as protected runaway: %+v", c)
	}
	// Open files over the threshold throughout, requested for the protected pid.
	steady := func(int) []*proc.Process { return []*proc.Process{sess(), mcp(10 * 1024)} }
	b := newBuilder(p, steady)
	b.OpenFiles = func(_ context.Context, pids []int) map[int]int {
		out := map[int]int{}
		for _, pid := range pids {
			if pid == 201 {
				out[pid] = 900
			}
		}
		return out
	}
	c := excluded(build(t, b, Request{}), 201)
	if c == nil || !strings.Contains(c.Reason, "open files") || !strings.Contains(c.Reason, "every sample") {
		t.Fatalf("protected open-files runaway not reported: %+v", c)
	}
}

// Pass-9 findings: an unobservable criterion is named as missing evidence
// (not "below"), and a policy-blocked selected runaway stays selected.
func TestRunawayUnobservableAndSelectedState(t *testing.T) {
	gen := func(int) []*proc.Process {
		p := withCPU(orphanMCP(100), 30)
		p.RSSKiB = nil // rss unobservable; cpu below threshold; open files unobservable
		return []*proc.Process{p}
	}
	r := build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans", "runaways")), gen), Request{Runaway: []int{100}})
	c := excluded(r, 100)
	if c == nil || !strings.Contains(c.Reason, "unobservable (missing evidence): rss, open files") || strings.Contains(c.Reason, "below every") {
		t.Fatalf("unobservable reason = %+v", c)
	}
	blocked := func(int) []*proc.Process { return []*proc.Process{hog(100)} }
	r = build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans")), blocked), Request{Runaway: []int{100}})
	if rc := runawayIn(r, 100); rc == nil || !rc.Selected || r.Plan != nil {
		t.Fatalf("policy-blocked selected runaway: rc=%+v plan=%v", rc, r.Plan != nil)
	}
}

// Pass-10 finding: --runaway can never widen --only.
func TestRunawaySelectionRespectsOnly(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{orphanMCP(100), hog(200)} }
	r := build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans", "runaways")), gen), Request{Only: []int{100}, Runaway: []int{200}})
	for _, tr := range treePlanTrees(r) {
		if tr == 200 {
			t.Fatal("--runaway tree outside --only planned")
		}
	}
	if c := excluded(r, 200); c == nil || !strings.Contains(c.Reason, "not listed in --only") {
		t.Fatalf("exclusion = %+v", c)
	}
	if got := treePlanTrees(r); len(got) != 1 || got[0] != 100 {
		t.Fatalf("trees = %v, want [100]", got)
	}
}

// Pass-11 finding: a protected pid named with --runaway is refused as
// protected (naming the harness) even when runaways is off.
func TestProtectedRunawayExplainedWhenOff(t *testing.T) {
	gen := func(int) []*proc.Process {
		sess := proc.FakeProcess(200, 8999, 501, "/Users/u/.local/bin/claude", []string{"claude"})
		mcp := withCPU(proc.FakeProcess(201, 200, 501, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"}), 50)
		return []*proc.Process{sess, mcp}
	}
	r := build(t, newBuilder(pol(t, runawayPolicy+modes("plan", "orphans")+modes("off", "runaways")), gen), Request{Runaway: []int{201}})
	c := excluded(r, 201)
	if c == nil || c.Verdict != taxonomy.VerdictProtected || !strings.Contains(c.Reason, "claude-code") || strings.Contains(c.Reason, "is off") {
		t.Fatalf("protected explanation = %+v", c)
	}
}
