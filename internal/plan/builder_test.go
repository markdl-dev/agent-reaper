package plan

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

const selfPID = 9000

var buildNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// seqCollector returns one snapshot per Collect call, built fresh by gen.
type seqCollector struct {
	gen   func(i int) []*proc.Process
	calls int
}

func (s *seqCollector) Collect(context.Context, proc.Options) (*proc.Snapshot, error) {
	ps := s.gen(s.calls)
	s.calls++
	me := proc.FakeProcess(selfPID, 8999, 501, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "plan"})
	sh := proc.FakeProcess(8999, 1, 501, "/bin/zsh", []string{"zsh"})
	return proc.NewFakeSnapshot(selfPID, 501, buildNow, append([]*proc.Process{me, sh}, ps...)...), nil
}

func pol(t *testing.T, extra string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte("version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[cleanup]\nstability_window = \"2s\"\nstability_samples = 2\n" + extra))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func modes(m string, cats ...string) string {
	var b strings.Builder
	for _, c := range cats {
		fmt.Fprintf(&b, "[cleanup.category.%s]\nmode = %q\n", c, m)
	}
	return b.String()
}

func newBuilder(p *policy.Policy, gen func(int) []*proc.Process) *Builder {
	return &Builder{
		Collector: &seqCollector{gen: gen}, Policy: p, Now: func() time.Time { return buildNow },
		OpenFiles: func(context.Context, []int) map[int]int { return map[int]int{} },
		User:      audit.User{UID: 501, Name: "tester"}, ToolVersion: "test", Platform: "darwin",
	}
}

func build(t *testing.T, b *Builder, req Request) *Result {
	t.Helper()
	r, err := b.Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func withCPU(p *proc.Process, v float64) *proc.Process { p.CPUPercent = &v; return p }

func orphanMCP(pid int) *proc.Process {
	return proc.FakeProcess(pid, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, "CLAUDECODE")
}

func child(pid, ppid int, exe string) *proc.Process {
	return proc.FakeProcess(pid, ppid, 501, exe, []string{exe})
}

func headlessChrome(pid int) *proc.Process {
	return proc.FakeProcess(pid, 1, 501, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--headless=new"})
}

func vite(pid int) *proc.Process {
	return proc.FakeProcess(pid, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js", "--port", "5173"})
}

func excluded(r *Result, pid int) *Candidate {
	for i := range r.Excluded {
		if r.Excluded[i].PID == pid {
			return &r.Excluded[i]
		}
	}
	return nil
}

func treePIDs(p *Plan) map[int][]int {
	out := map[int][]int{}
	if p == nil {
		return out
	}
	for _, t := range p.Trees {
		for _, m := range t.Members {
			out[t.Root] = append(out[t.Root], m.Identity.PID)
		}
	}
	return out
}

// AP-2: only the genuine orphan is planned; decoys are excluded with verdict
// and reason; protected candidates name their class and harness (FR-011).
func TestBuilderAP2(t *testing.T) {
	gen := func(int) []*proc.Process {
		sess := proc.FakeProcess(200, 8999, 501, "/Users/u/.local/bin/claude", []string{"claude"})
		liveMCP := proc.FakeProcess(201, 200, 501, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"})
		gwLike := proc.FakeProcess(300, 1, 501, "/Users/u/.local/bin/openclaw", []string{"openclaw", "gateway"})
		decoy := proc.FakeProcess(400, 1, 501, "/usr/bin/python3", []string{"python3", "w.py", "claude", "mcp"})
		return []*proc.Process{orphanMCP(100), sess, liveMCP, gwLike, decoy}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{Only: []int{100, 201, 300, 400}})
	if r.Plan == nil {
		t.Fatal("no plan")
	}
	if got := treePIDs(r.Plan); len(got) != 1 || len(got[100]) != 1 {
		t.Fatalf("trees = %v, want only orphan 100", got)
	}
	for _, pid := range []int{201, 300, 400} {
		c := excluded(r, pid)
		if c == nil || c.Verdict == "" || c.Reason == "" {
			t.Errorf("decoy %d not excluded with verdict and reason: %+v", pid, c)
		}
	}
	if c := excluded(r, 201); c == nil || c.Verdict != taxonomy.VerdictProtected || !strings.Contains(c.Reason, "live-parent-mcp") || !strings.Contains(c.Reason, "claude-code") {
		t.Errorf("protected decoy must name class and owning harness: %+v", c)
	}
	m := r.Plan.Trees[0].Members[0]
	if m.Category != policy.CategoryOrphans || m.Identity.ExeHash == "" || m.Reason == "" || len(m.Evidence) == 0 {
		t.Errorf("member = %+v", m)
	}
	if r.Plan.Kind != KindCleanup || r.Plan.Action != ActionGracefulStop || !ValidID(r.Plan.ID) ||
		!r.Plan.Expires.Equal(buildNow.Add(15*time.Minute)) || r.Plan.PolicyFingerprint == "" || time.Duration(r.Plan.Wait) != 10*time.Second {
		t.Errorf("plan header = %+v", r.Plan)
	}
}

// H03: activity that flips between samples is not consistently idle.
func TestStabilityFlipExcluded(t *testing.T) {
	gen := func(i int) []*proc.Process {
		if i == 1 {
			return []*proc.Process{withCPU(orphanMCP(100), 40)}
		}
		return []*proc.Process{orphanMCP(100)}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{})
	if r.Plan != nil {
		t.Fatalf("flipping process planned: %v", treePIDs(r.Plan))
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "sample 2") {
		t.Fatalf("flip exclusion = %+v", c)
	}
}

func TestIdentityOrMembershipChangeAcrossSamples(t *testing.T) {
	cases := map[string]func(i int) []*proc.Process{
		"root restarted": func(i int) []*proc.Process {
			p := orphanMCP(100)
			if i == 1 {
				p.StartTime = p.StartTime.Add(time.Second)
			}
			return []*proc.Process{p}
		},
		"root exec": func(i int) []*proc.Process {
			p := orphanMCP(100)
			if i == 1 {
				p.Comm = "other"
			}
			return []*proc.Process{p}
		},
		"member appeared": func(i int) []*proc.Process {
			ps := []*proc.Process{orphanMCP(100)}
			if i == 1 {
				ps = append(ps, child(101, 100, "/bin/sleep"))
			}
			return ps
		},
		"member replaced": func(i int) []*proc.Process {
			c := child(101, 100, "/bin/sleep")
			if i == 1 {
				c.StartTime = c.StartTime.Add(time.Second)
			}
			return []*proc.Process{orphanMCP(100), c}
		},
	}
	for name, gen := range cases {
		r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{})
		if r.Plan != nil {
			t.Errorf("%s: planned %v", name, treePIDs(r.Plan))
		}
		if excluded(r, 100) == nil {
			t.Errorf("%s: root not reported as excluded", name)
		}
	}
}

// FR-010: one ineligible descendant excludes the whole tree and is named.
func TestTreeBlockedByDescendant(t *testing.T) {
	blockers := map[string]func(c *proc.Process){
		"tty":        func(c *proc.Process) { c.HasTTY = true },
		"unreadable": func(c *proc.Process) { c.DetailsReadable, c.ReadError = false, "denied" },
		"young":      func(c *proc.Process) { c.StartTime = buildNow },
		"busy":       func(c *proc.Process) { withCPU(c, 50) },
		"service":    func(c *proc.Process) { c.ServiceLabel = "com.example.job" },
	}
	for name, mut := range blockers {
		gen := func(int) []*proc.Process {
			c := child(101, 100, "/bin/sleep")
			mut(c)
			return []*proc.Process{orphanMCP(100), c}
		}
		r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{})
		if r.Plan != nil {
			t.Errorf("%s: tree planned despite blocked descendant", name)
		}
		if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "101") {
			t.Errorf("%s: blocking member not named: %+v", name, c)
		}
	}
	// A member category not in plan mode blocks the tree too.
	gen := func(int) []*proc.Process {
		return []*proc.Process{orphanMCP(100), proc.FakeProcess(101, 100, 501, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js"})}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{})
	if r.Plan != nil {
		t.Fatal("tree with a dev-server member planned while dev-servers are report-only")
	}
	if c := excluded(r, 100); c == nil || !strings.Contains(c.Reason, "dev-servers") {
		t.Fatalf("category block not explained: %+v", c)
	}
}

func TestTreeMembersRootFirstWithCategories(t *testing.T) {
	gen := func(int) []*proc.Process {
		return []*proc.Process{vite(100), child(101, 100, "/bin/sh"), child(102, 101, "/bin/sleep")}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "dev-servers")), gen), Request{})
	if r.Plan == nil {
		t.Fatalf("no plan; excluded=%+v", r.Excluded)
	}
	tr := r.Plan.Trees[0]
	if tr.Category != policy.CategoryDevServers || len(tr.Members) != 3 || tr.Members[0].Identity.PID != 100 ||
		tr.Members[1].Identity.PID != 101 || tr.Members[2].Identity.PID != 102 {
		t.Fatalf("tree = %+v", tr)
	}
	for _, m := range tr.Members[1:] {
		if m.Category != policy.CategoryDevServers {
			t.Errorf("unrecognised member %d category %s, want tree category", m.Identity.PID, m.Category)
		}
	}
}

// SC-001 (T067): with every category in plan mode, the genuine orphan trees of
// all three categories (agent helper, headless browser with a helper child,
// dev server) are planned, each under its own category.
func TestAllCategoriesPlanGenuineOrphanTrees(t *testing.T) {
	gen := func(int) []*proc.Process {
		return []*proc.Process{orphanMCP(100), headlessChrome(200), child(201, 200, "/bin/sleep"), vite(300)}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans", "browsers", "dev-servers")), gen), Request{})
	if r.Plan == nil {
		t.Fatalf("no plan; excluded=%+v report-only=%+v", r.Excluded, r.ReportOnly)
	}
	want := map[int]struct {
		cat     policy.Category
		members []int
	}{
		100: {policy.CategoryOrphans, []int{100}},
		200: {policy.CategoryBrowsers, []int{200, 201}},
		300: {policy.CategoryDevServers, []int{300}},
	}
	if len(r.Plan.Trees) != len(want) {
		t.Fatalf("trees = %v, want roots 100, 200, 300", treePIDs(r.Plan))
	}
	for _, tr := range r.Plan.Trees {
		w, ok := want[tr.Root]
		if !ok || tr.Category != w.cat || !reflect.DeepEqual(treePIDs(r.Plan)[tr.Root], w.members) {
			t.Errorf("tree %d: category %s members %v, want %+v", tr.Root, tr.Category, treePIDs(r.Plan)[tr.Root], w)
		}
	}
}

func TestOnlyRestrictsRoots(t *testing.T) {
	gen := func(int) []*proc.Process {
		return []*proc.Process{orphanMCP(100), orphanMCP(110), child(111, 110, "/bin/sleep")}
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{Only: []int{110}})
	got := treePIDs(r.Plan)
	if len(got) != 1 || len(got[110]) != 2 {
		t.Fatalf("trees = %v, want only tree 110", got)
	}
	r = build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{Only: []int{111, 4242}})
	if r.Plan != nil {
		t.Fatalf("listing a member must not plan its tree: %v", treePIDs(r.Plan))
	}
	if c := excluded(r, 111); c == nil || !strings.Contains(c.Reason, "not a tree root") {
		t.Errorf("listed non-root = %+v", c)
	}
	if c := excluded(r, 4242); c == nil || !strings.Contains(c.Reason, "not found") {
		t.Errorf("listed missing pid = %+v", c)
	}
}

func TestReportOnlyAndOffCategories(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{orphanMCP(100), headlessChrome(200), vite(300)} }
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")+modes("off", "dev-servers")), gen), Request{})
	if got := treePIDs(r.Plan); len(got) != 1 || got[100] == nil {
		t.Fatalf("trees = %v", got)
	}
	var ro []int
	for _, c := range r.ReportOnly {
		ro = append(ro, c.PID)
	}
	if len(ro) != 1 || ro[0] != 200 {
		t.Fatalf("report-only = %v, want [200] (browsers default report; dev-servers off)", ro)
	}
	if excluded(r, 300) != nil {
		t.Fatal("off category must not be evaluated")
	}
}

func TestDefaultPolicyNeverPlans(t *testing.T) {
	gen := func(int) []*proc.Process { return []*proc.Process{orphanMCP(100), headlessChrome(200), vite(300)} }
	r := build(t, newBuilder(pol(t, ""), gen), Request{Only: []int{100}})
	if r.Plan != nil {
		t.Fatal("default policy saved a plan")
	}
	if len(r.ReportOnly) != 1 || r.ReportOnly[0].PID != 100 {
		t.Fatalf("report-only = %+v", r.ReportOnly)
	}
}

func TestNothingEligibleNoPlan(t *testing.T) {
	r := build(t, newBuilder(pol(t, modes("apply", "orphans")), func(int) []*proc.Process { return nil }), Request{})
	if r.Plan != nil {
		t.Fatal("empty host produced a plan")
	}
}

func TestStabilitySampleCount(t *testing.T) {
	sc := &seqCollector{gen: func(int) []*proc.Process { return []*proc.Process{orphanMCP(100)} }}
	b := newBuilder(pol(t, modes("plan", "orphans")), nil)
	b.Collector = sc
	build(t, b, Request{})
	if sc.calls != 2 {
		t.Fatalf("collections = %d, want stability_samples = 2", sc.calls)
	}
}

// Pass-2 finding: a process that was a member of another orphan tree in an
// earlier sample is not a stable root even if it is a root later.
func TestStabilityRootMustStayRoot(t *testing.T) {
	gen := func(i int) []*proc.Process {
		if i == 0 {
			// sample 1: 101 is a member of orphan tree 100
			return []*proc.Process{orphanMCP(100), func() *proc.Process { c := orphanMCP(101); c.PPID = 100; return c }()}
		}
		return []*proc.Process{orphanMCP(101)} // sample 2: parent exited, 101 reparented
	}
	r := build(t, newBuilder(pol(t, modes("plan", "orphans")), gen), Request{})
	for _, tr := range treePlanTrees(r) {
		if tr == 101 {
			t.Fatal("process that was a tree member in sample 1 planned as a root")
		}
	}
	if c := excluded(r, 101); c == nil || !strings.Contains(c.Reason, "not a tree root in sample 1") {
		t.Fatalf("exclusion = %+v", c)
	}
}

func treePlanTrees(r *Result) []int {
	var out []int
	if r.Plan != nil {
		for _, t := range r.Plan.Trees {
			out = append(out, t.Root)
		}
	}
	return out
}
