package plan

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Builder turns repeated observations into a cleanup plan (spec FR-001,
// FR-005, FR-008…FR-017; research R1). It never signals processes and writes
// nothing; persistence is done by Create.
type Builder struct {
	Collector   proc.Collector
	Policy      *policy.Policy
	Home        string
	Now         func() time.Time
	OpenFiles   func(ctx context.Context, pids []int) map[int]int
	User        audit.User
	ToolVersion string
	Platform    string
}

// Request narrows a build.
type Request struct {
	Only    []int // restrict to trees rooted at these pids (FR-008)
	Runaway []int // explicitly selected runaway roots (FR-014)
}

// Result is a build outcome. Plan is nil when nothing is eligible (FR-005).
type Result struct {
	Plan       *Plan
	ReportOnly []Candidate
	Excluded   []Candidate
	Runaway    []RunawayCandidate
	Samples    int
	Overrides  []policy.Override
}

// sample is one stability observation.
type sample struct {
	snap   *proc.Snapshot
	normal *classify.Result
	ignore *classify.Result
	files  map[int]int
}

// Build takes the stability samples and evaluates eligibility.
func (b *Builder) Build(ctx context.Context, req Request) (*Result, error) {
	pol := b.Policy
	n := pol.Cleanup.StabilitySamples
	samples := make([]sample, 0, n)
	for i := 0; i < n; i++ {
		snap, err := b.Collector.Collect(ctx, proc.Options{SampleWindow: pol.Cleanup.StabilitySampleWindow(), Home: b.Home})
		if err != nil {
			return nil, fmt.Errorf("stability sample %d: %w", i+1, err)
		}
		s := sample{snap: snap, normal: classify.ClassifyWith(snap, pol, classify.Options{}),
			ignore: classify.ClassifyWith(snap, pol, classify.Options{IgnoreActivity: true})}
		s.files = b.countRunawayFiles(ctx, s)
		samples = append(samples, s)
	}
	ev := &evaluation{b: b, pol: pol, samples: samples, req: req, only: setOf(req.Only), runawaySel: setOf(req.Runaway)}
	return ev.run(), nil
}

type evaluation struct {
	b          *Builder
	pol        *policy.Policy
	samples    []sample
	req        Request
	only       map[int]bool
	runawaySel map[int]bool

	trees      []Tree
	reportOnly []Candidate
	excluded   []Candidate
	runaway    []RunawayCandidate
	listed     map[int]bool // pids already placed in some list
}

func setOf(pids []int) map[int]bool {
	m := map[int]bool{}
	for _, p := range pids {
		m[p] = true
	}
	return m
}

func (e *evaluation) last() sample { return e.samples[len(e.samples)-1] }

func (e *evaluation) wanted(root int) bool { return len(e.only) == 0 || e.only[root] }

func (e *evaluation) run() *Result {
	e.listed = map[int]bool{}
	last := e.last()
	roots := map[int]bool{}
	for _, s := range e.samples {
		for pid, it := range s.normal.Items {
			if it.TreeRoot == 0 && it.Verdict == taxonomy.VerdictOrphanCandidate {
				roots[pid] = true
			}
		}
	}
	for pid, it := range last.normal.Items {
		if it.TreeRoot == 0 {
			roots[pid] = true
		}
	}
	for _, pid := range sortedKeys(roots) {
		if e.wanted(pid) {
			e.considerRoot(pid)
		}
	}
	e.considerRunaways()
	e.reportListed()
	e.reportOthers()

	res := &Result{ReportOnly: e.reportOnly, Excluded: e.excluded, Runaway: e.runaway, Samples: len(e.samples),
		Overrides: display.Overrides(e.pol.Overrides)}
	if len(e.trees) > 0 {
		sort.Slice(e.trees, func(i, j int) bool { return e.trees[i].Root < e.trees[j].Root })
		now := e.b.Now().UTC()
		res.Plan = &Plan{
			V: 1, ID: NewID(now), Kind: KindCleanup, Created: now, Expires: now.Add(e.pol.Cleanup.PlanExpiry),
			User: e.b.User, ToolVersion: e.b.ToolVersion, Platform: e.b.Platform,
			PolicyFingerprint: e.pol.Fingerprint(), Overrides: res.Overrides, Action: ActionGracefulStop,
			Wait: Duration(e.pol.Cleanup.Wait), Trees: e.trees, ReportOnly: e.reportOnly, Excluded: e.excluded,
		}
	}
	return res
}

func sortedKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

func sortedPIDs(r *classify.Result) []int {
	out := make([]int, 0, len(r.Items))
	for pid := range r.Items {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

// considerRoot evaluates one potential tree root (any agent-related process
// that is a root in the last sample).
func (e *evaluation) considerRoot(pid int) {
	last := e.last()
	it := last.normal.Items[pid]
	ever := -1 // first sample in which pid was a candidate root
	for i, s := range e.samples {
		if si := s.normal.Items[pid]; si != nil && si.TreeRoot == 0 && si.Verdict == taxonomy.VerdictOrphanCandidate {
			ever = i
			break
		}
	}
	if it == nil {
		if ever >= 0 {
			first := e.samples[ever].normal.Items[pid]
			cat, _ := policy.CategoryOf(first.Role, "")
			if e.pol.CategoryPolicy(cat).Mode != policy.ModeOff {
				e.exclude(first, cat, fmt.Sprintf("not consistently eligible: process %d absent in sample %d of %d", pid, len(e.samples), len(e.samples)))
			}
		}
		return
	}
	if !it.AgentRelated {
		return
	}
	treeCat, ok := policy.CategoryOf(it.Role, "")
	if !ok {
		return // not a cleanup category (sessions, gateways, runtimes …)
	}
	if e.pol.CategoryPolicy(treeCat).Mode == policy.ModeOff {
		return // FR-016: off categories are not evaluated
	}
	members := treeMembers(last.snap, pid)
	if it.Verdict != taxonomy.VerdictOrphanCandidate && ever < 0 {
		if it.Lineage == classify.LineageDetached || hasEvidence(it, "tree-blocked") {
			e.exclude(it, treeCat, candidateReason(it))
		}
		return
	}
	if why := e.stable(members, false); why != "" {
		e.exclude(it, treeCat, why)
		return
	}
	cats, why := e.memberCategories(last.normal, members, treeCat)
	if why != "" {
		e.exclude(it, treeCat, why)
		return
	}
	switch e.effectiveMode(treeCat, cats) {
	case policy.ModeOff:
		e.exclude(it, treeCat, "a member's cleanup category is off")
	case policy.ModeReport:
		e.reportOnly = append(e.reportOnly, candidate(it, treeCat, "eligible; category mode is report"))
		e.listed[pid] = true
	default:
		e.trees = append(e.trees, e.tree(last.normal, members, treeCat, cats, false, nil))
		for _, m := range members {
			e.listed[m.PID] = true
		}
	}
}

// treeMembers is the root followed by its descendants, breadth-first.
func treeMembers(s *proc.Snapshot, root int) []*proc.Process {
	out := []*proc.Process{s.Processes[root]}
	return append(out, s.Descendants(root)...)
}

func hasEvidence(it *classify.Item, code string) bool {
	for _, ev := range it.Evidence {
		if ev.Code == code {
			return true
		}
	}
	return false
}

func sameProc(a, b *proc.Process, commTrusted bool) bool {
	return a.Identity.SameProcess(b.Identity) && a.Executable == b.Executable &&
		proc.SameImage(a.Comm, b.Comm, a.Executable, b.Executable, commTrusted)
}

// stable checks that every sample shows the same members with the same
// identities, each an orphan-candidate of this tree (ignoreActivity selects the
// runaway classification). It returns "" or the first failure.
func (e *evaluation) stable(members []*proc.Process, ignoreActivity bool) string {
	root := members[0].PID
	want := map[int]*proc.Process{}
	for _, m := range members {
		want[m.PID] = m
	}
	for i, s := range e.samples {
		r := s.normal
		if ignoreActivity {
			r = s.ignore
		}
		commTrusted := s.snap.Platform == "darwin"
		got := treeMembers(s.snap, root)
		if got[0] == nil {
			return fmt.Sprintf("not consistently eligible: process %d absent in sample %d of %d", root, i+1, len(e.samples))
		}
		if len(got) != len(members) {
			return fmt.Sprintf("not consistently eligible: tree membership changed in sample %d of %d", i+1, len(e.samples))
		}
		for _, g := range got {
			w := want[g.PID]
			if w == nil || !sameProc(w, g, commTrusted) {
				return fmt.Sprintf("not consistently eligible: process %d identity or tree membership changed in sample %d of %d", g.PID, i+1, len(e.samples))
			}
			gi := r.Items[g.PID]
			if gi == nil || gi.Verdict != taxonomy.VerdictOrphanCandidate {
				reason := "not observed"
				if gi != nil {
					reason = gi.Verdict + ": " + display.Path(gi.Reason)
				}
				return fmt.Sprintf("not consistently eligible: process %d in sample %d of %d was %s", g.PID, i+1, len(e.samples), reason)
			}
			if g.PID == root && gi.TreeRoot != 0 {
				return fmt.Sprintf("not consistently eligible: process %d was not a tree root in sample %d of %d (member of tree %d)", root, i+1, len(e.samples), gi.TreeRoot)
			}
			if g.PID != root && gi.TreeRoot != root {
				return fmt.Sprintf("not consistently eligible: process %d not attributed to tree %d in sample %d of %d", g.PID, root, i+1, len(e.samples))
			}
		}
	}
	return ""
}

// memberCategories assigns each member its own category (FR-012).
func (e *evaluation) memberCategories(r *classify.Result, members []*proc.Process, treeCat policy.Category) ([]policy.Category, string) {
	cats := make([]policy.Category, len(members))
	for i, m := range members {
		it := r.Items[m.PID]
		role := it.Role
		if it.Inherited {
			// A role inherited from an ancestor is not the member's own:
			// such members take the tree's category (FR-012).
			role = taxonomy.RoleNone
		}
		c, ok := policy.CategoryOf(role, treeCat)
		if !ok {
			return nil, fmt.Sprintf("member %d (%s) has no cleanup category (role %s)", m.PID, display.Name(m.Executable), r.Items[m.PID].Role)
		}
		if i > 0 && !e.pol.CategoryPolicy(c).Mode.AtLeast(policy.ModePlan) && e.pol.CategoryPolicy(treeCat).Mode.AtLeast(policy.ModePlan) {
			return nil, fmt.Sprintf("member %d (%s) is category %s, which is in %s mode", m.PID, display.Name(m.Executable), c, e.pol.CategoryPolicy(c).Mode)
		}
		cats[i] = c
	}
	return cats, ""
}

// effectiveMode is the least authority among the tree's categories.
func (e *evaluation) effectiveMode(treeCat policy.Category, cats []policy.Category) policy.Mode {
	mode := e.pol.CategoryPolicy(treeCat).Mode
	for _, c := range cats {
		if m := e.pol.CategoryPolicy(c).Mode; !m.AtLeast(mode) {
			mode = m
		}
	}
	return mode
}

func (e *evaluation) tree(r *classify.Result, members []*proc.Process, treeCat policy.Category, cats []policy.Category, runaway bool, ms []Measurement) Tree {
	t := Tree{Category: treeCat, Root: members[0].PID, Runaway: runaway, Measurements: ms}
	for i, m := range members {
		it := r.Items[m.PID]
		t.Members = append(t.Members, Member{
			Identity: NewIdentity(m.PID, m.StartTime, m.UID, m.Executable, m.Comm, m.PPID, m.PGID, display.Path(m.Executable), display.Path(m.Comm)),
			Category: cats[i], Role: string(it.Role), Harness: string(it.Harness),
			Reason: display.Path(it.Reason), Evidence: display.Evidence(it.Evidence),
		})
	}
	return t
}

func candidate(it *classify.Item, cat policy.Category, reason string) Candidate {
	return Candidate{PID: it.Process.PID, Name: display.Name(it.Process.Executable), Category: cat, Verdict: it.Verdict, Reason: reason}
}

// candidateReason explains a non-candidate verdict; protected ones name their
// class and owning harness so the operator can use that harness's own
// controls (FR-011, FR-015).
func candidateReason(it *classify.Item) string {
	reason := display.Path(it.Reason)
	if it.Verdict == taxonomy.VerdictProtected && it.Protection != nil {
		owner := string(it.Harness)
		if owner == "" || owner == string(taxonomy.HarnessNone) {
			owner = "no recognised harness"
		}
		return fmt.Sprintf("protected (class %s; owning harness %s): %s; use the owning harness's own controls", it.Protection.Class, owner, reason)
	}
	return reason
}

func (e *evaluation) exclude(it *classify.Item, cat policy.Category, reason string) {
	if e.listed[it.Process.PID] {
		return
	}
	e.excluded = append(e.excluded, candidate(it, cat, reason))
	e.listed[it.Process.PID] = true
}

// reportListed explains every --only / --runaway pid that did not end up in a
// list (FR-008, FR-014): it is never added.
func (e *evaluation) reportListed() {
	last := e.last()
	runawaysOff := e.pol.CategoryPolicy(policy.CategoryRunaways).Mode == policy.ModeOff
	for _, pid := range append(append([]int{}, e.req.Only...), e.req.Runaway...) {
		it := last.normal.Items[pid]
		if e.runawaySel[pid] && it != nil && it.Verdict == taxonomy.VerdictProtected {
			// Protection explains the refusal first (FR-011, FR-015), before
			// any mode or --only message.
			if !e.listed[pid] {
				cat, _ := policy.CategoryOf(it.Role, "")
				e.exclude(it, cat, it.Verdict+": "+candidateReason(it))
			}
			continue
		}
		if e.runawaySel[pid] && len(e.only) > 0 && !e.only[pid] && it != nil {
			e.dropExcludedPID(pid)
			delete(e.listed, pid)
			cat, _ := policy.CategoryOf(it.Role, "")
			e.exclude(it, cat, "named with --runaway but not listed in --only; --only restricts every planned tree")
			continue
		}
		if e.runawaySel[pid] && runawaysOff && it != nil {
			// The explicit runaway request is explained by the off mode, which
			// replaces any generic exclusion of the same pid.
			e.dropExcludedPID(pid)
			delete(e.listed, pid)
			e.exclude(it, policy.CategoryRunaways, "category runaways is off; not evaluated for cleanup")
			continue
		}
		if e.listed[pid] {
			continue
		}
		if it == nil {
			e.excluded = append(e.excluded, Candidate{PID: pid, Verdict: "absent", Reason: "process not found"})
			e.listed[pid] = true
			continue
		}
		cat, _ := policy.CategoryOf(it.Role, "")
		switch {
		case it.TreeRoot != 0:
			e.exclude(it, cat, fmt.Sprintf("not a tree root (member of tree %d); listed processes must be roots", it.TreeRoot))
		case it.Verdict == taxonomy.VerdictOrphanCandidate && cat != "" && e.pol.CategoryPolicy(cat).Mode == policy.ModeOff:
			e.exclude(it, cat, fmt.Sprintf("category %s is off; not evaluated for cleanup", cat))
		case it.Verdict == taxonomy.VerdictOrphanCandidate:
			e.exclude(it, cat, "eligible but not selectable here (not requested)")
		default:
			e.exclude(it, cat, it.Verdict+": "+candidateReason(it))
		}
	}
}

// reportOthers lists remaining detached agent workers in evaluated categories
// that are not eligible, so the preview explains why they were left alone.
func (e *evaluation) reportOthers() {
	if len(e.only) > 0 || len(e.runawaySel) > 0 {
		return // an explicit selection keeps the preview focused on it
	}
	last := e.last()
	for _, pid := range sortedPIDs(last.normal) {
		it := last.normal.Items[pid]
		if e.listed[pid] || !it.AgentRelated || it.TreeRoot != 0 || it.Lineage != classify.LineageDetached ||
			it.Verdict == taxonomy.VerdictOrphanCandidate || it.Verdict == taxonomy.VerdictNotAgent {
			continue
		}
		cat, ok := policy.CategoryOf(it.Role, "")
		if !ok || e.pol.CategoryPolicy(cat).Mode == policy.ModeOff {
			continue
		}
		e.exclude(it, cat, candidateReason(it))
	}
}
