package plan

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// RunawayCandidate is a busy tree root that satisfies every orphan-candidate
// condition except idleness and exceeds a runaway threshold in every
// stability sample (spec FR-013). It enters a plan only when selected
// (FR-014).
type RunawayCandidate struct {
	PID          int           `json:"pid"`
	Name         string        `json:"name"`
	Measurements []Measurement `json:"measurements"`
	Selected     bool          `json:"selected"`
}

// preCandidates are roots that are candidates only when activity is ignored.
func preCandidates(s sample) []int {
	var out []int
	for pid, it := range s.ignore.Items {
		if it.TreeRoot == 0 && it.Verdict == taxonomy.VerdictOrphanCandidate {
			if n := s.normal.Items[pid]; n == nil || n.Verdict != taxonomy.VerdictOrphanCandidate {
				out = append(out, pid)
			}
		}
	}
	return out
}

// ignoreRoots are roots that are candidates when activity is ignored, idle or
// busy in this sample.
func ignoreRoots(s sample) []int {
	var out []int
	for pid, it := range s.ignore.Items {
		if it.TreeRoot == 0 && it.Verdict == taxonomy.VerdictOrphanCandidate {
			out = append(out, pid)
		}
	}
	return out
}

// protectedWorkers are protected worker-role processes; they are measured so
// that a protected runaway can be reported (FR-015), never targeted.
func protectedWorkers(s sample) []int {
	var out []int
	for pid, it := range s.normal.Items {
		if it.Verdict == taxonomy.VerdictProtected && taxonomy.WorkerRole(it.Role) {
			out = append(out, pid)
		}
	}
	return out
}

// countRunawayFiles counts open files for every root that could be a runaway
// in this sample — including samples where it happens to be idle, so a root
// over the open-file threshold throughout is measured in every sample
// (research R2: the darwin helper runs for these processes only).
func (b *Builder) countRunawayFiles(ctx context.Context, s sample) map[int]int {
	if b.Policy.CategoryPolicy(policy.CategoryRunaways).Mode == policy.ModeOff {
		return map[int]int{} // FR-016: an off category is not evaluated
	}
	pids := append(ignoreRoots(s), protectedWorkers(s)...)
	if len(pids) == 0 || b.OpenFiles == nil {
		return map[int]int{}
	}
	return b.OpenFiles(ctx, pids)
}

// measure returns one sample's measurement of pid against the thresholds;
// unobservable values are nil and never count (FR-013).
func (e *evaluation) measure(s sample, pid int) Measurement {
	c := e.pol.Cleanup
	m := Measurement{Exceeded: []string{}}
	p := s.snap.Processes[pid]
	if p == nil {
		return m
	}
	if p.RSSKiB != nil {
		v := *p.RSSKiB
		m.RSSKiB = &v
		if v > c.RunawayRSSMiB*1024 {
			m.Exceeded = append(m.Exceeded, fmt.Sprintf("rss > %d MiB", c.RunawayRSSMiB))
		}
	}
	if p.CPUPercent != nil {
		v := *p.CPUPercent
		m.CPUPercent = &v
		if v > c.RunawayCPUPercent {
			m.Exceeded = append(m.Exceeded, fmt.Sprintf("cpu > %g%%", c.RunawayCPUPercent))
		}
	}
	if n, ok := s.files[pid]; ok {
		v := n
		m.OpenFiles = &v
		if v > c.RunawayOpenFiles {
			m.Exceeded = append(m.Exceeded, fmt.Sprintf("open files > %d", c.RunawayOpenFiles))
		}
	}
	return m
}

// sustained returns the threshold descriptions exceeded in every sample in
// which ok(sample) holds for pid; empty when any sample fails ok or shares no
// exceeded criterion.
func (e *evaluation) sustained(pid int, ok func(sample) bool) []string {
	var common map[string]string
	for i, s := range e.samples {
		if !ok(s) {
			return nil
		}
		here := map[string]string{}
		for _, x := range e.measure(s, pid).Exceeded {
			here[criterion(x)] = x
		}
		if i == 0 {
			common = here
			continue
		}
		for c := range common {
			if _, found := here[c]; !found {
				delete(common, c)
			}
		}
	}
	var out []string
	for _, x := range common {
		out = append(out, x)
	}
	sort.Strings(out)
	return out
}

// unobservable names the criteria a measurement could not observe.
func unobservable(m Measurement) []string {
	var out []string
	if m.RSSKiB == nil {
		out = append(out, "rss")
	}
	if m.CPUPercent == nil {
		out = append(out, "cpu")
	}
	if m.OpenFiles == nil {
		out = append(out, "open files")
	}
	return out
}

// criterion names the resource of an Exceeded entry ("rss", "cpu", "open").
func criterion(exceeded string) string {
	if f := strings.Fields(exceeded); len(f) > 0 {
		return f[0]
	}
	return exceeded
}

func (e *evaluation) considerRunaways() {
	if e.pol.CategoryPolicy(policy.CategoryRunaways).Mode == policy.ModeOff {
		return // FR-016: an off category is not evaluated (selected pids are explained by reportListed)
	}
	last := e.last()
	roots := map[int]bool{}
	for _, s := range e.samples {
		for _, pid := range preCandidates(s) {
			roots[pid] = true
		}
	}
	for _, pid := range sortedKeys(roots) {
		e.considerRunaway(pid)
	}
	// FR-015: protected workers over a threshold are reported, never targeted.
	for _, pid := range sortedPIDs(last.normal) {
		it := last.normal.Items[pid]
		if e.listed[pid] || it.Verdict != taxonomy.VerdictProtected || !taxonomy.WorkerRole(it.Role) {
			continue
		}
		if len(e.only) > 0 && !e.only[pid] && !e.runawaySel[pid] {
			continue
		}
		common := e.sustained(pid, func(s sample) bool {
			si := s.normal.Items[pid]
			return si != nil && si.Verdict == taxonomy.VerdictProtected && sameProc(si.Process, it.Process, s.snap.Platform == "darwin")
		})
		if len(common) == 0 {
			continue // FR-013/FR-015: only a threshold exceeded throughout the window counts
		}
		cat, _ := policy.CategoryOf(it.Role, "")
		e.exclude(it, cat, fmt.Sprintf("exceeds runaway threshold (%s) in every sample but %s", strings.Join(common, ", "), candidateReason(it)))
	}
}

func (e *evaluation) considerRunaway(pid int) {
	last := e.last()
	it := last.ignore.Items[pid]
	selected := e.runawaySel[pid]
	if it == nil {
		return
	}
	if len(e.only) > 0 && !e.only[pid] {
		// --only is the operator's allowlist: --runaway can never widen it
		// (FR-008). A selected pid outside it is explained by reportListed.
		return
	}
	members := treeMembers(last.snap, pid)
	if members[0] == nil {
		return
	}
	explain := func(reason string) {
		if selected {
			// The runaway-specific reason replaces any orphan exclusion.
			e.dropExcluded(members[:1])
			delete(e.listed, pid)
			e.exclude(last.normal.Items[pid], policy.CategoryRunaways, reason)
		}
	}
	if why := e.stable(members, true); why != "" {
		explain(why)
		return
	}
	ms := make([]Measurement, len(e.samples))
	common := map[string]bool{}
	for i, s := range e.samples {
		ms[i] = e.measure(s, pid)
		if len(ms[i].Exceeded) == 0 {
			if unobs := unobservable(ms[i]); len(unobs) > 0 {
				explain(fmt.Sprintf("no observable runaway threshold exceeded in sample %d of %d; unobservable (missing evidence): %s", i+1, len(e.samples), strings.Join(unobs, ", ")))
			} else {
				explain(fmt.Sprintf("below every runaway threshold in sample %d of %d", i+1, len(e.samples)))
			}
			return
		}
		here := map[string]bool{}
		for _, x := range ms[i].Exceeded {
			here[criterion(x)] = true
		}
		if i == 0 {
			common = here
			continue
		}
		for c := range common {
			if !here[c] {
				delete(common, c)
			}
		}
	}
	if len(common) == 0 {
		// FR-013: the same threshold must be exceeded throughout the window.
		explain("no single runaway threshold was exceeded in every sample")
		return
	}
	// Selected records the operator's request, whatever policy then permits.
	rc := RunawayCandidate{PID: pid, Name: display.Name(members[0].Executable), Measurements: ms, Selected: selected}
	if !selected {
		// Listed as a runaway candidate instead of as excluded.
		e.dropExcluded(members[:1])
		e.runaway = append(e.runaway, rc)
		e.listed[pid] = true
		return
	}
	cats, why := e.runawayCategories(last.ignore, members)
	if why != "" {
		e.runaway = append(e.runaway, rc)
		explain(why)
		return
	}
	if m := e.effectiveMode(policy.CategoryRunaways, cats); !m.AtLeast(policy.ModePlan) {
		e.runaway = append(e.runaway, rc)
		explain(fmt.Sprintf("selected runaway, but the runaways category (or a member's category) is in %s mode", m))
		return
	}
	e.runaway = append(e.runaway, rc)
	e.trees = append(e.trees, e.tree(last.ignore, members, policy.CategoryRunaways, cats, true, ms))
	// A selected runaway that was also excluded as an orphan is now planned.
	e.dropExcluded(members)
	for _, m := range members {
		e.listed[m.PID] = true
	}
}

// runawayCategories assigns member categories for a runaway tree; every
// member's own category, the root's included, must permit planning (FR-012).
func (e *evaluation) runawayCategories(r *classify.Result, members []*procAlias) ([]policy.Category, string) {
	cats := make([]policy.Category, len(members))
	for i, m := range members {
		it := r.Items[m.PID]
		role := it.Role
		if it.Inherited {
			role = taxonomy.RoleNone
		}
		c, ok := policy.CategoryOf(role, policy.CategoryRunaways)
		if !ok {
			return nil, fmt.Sprintf("member %d (%s) has no cleanup category (role %s)", m.PID, display.Name(m.Executable), it.Role)
		}
		if mode := e.pol.CategoryPolicy(c).Mode; !mode.AtLeast(policy.ModePlan) {
			return nil, fmt.Sprintf("member %d (%s) is category %s, which is in %s mode", m.PID, display.Name(m.Executable), c, mode)
		}
		cats[i] = c
	}
	return cats, ""
}

func (e *evaluation) dropExcludedPID(pid int) {
	kept := e.excluded[:0]
	for _, c := range e.excluded {
		if c.PID != pid {
			kept = append(kept, c)
		}
	}
	e.excluded = kept
}

func (e *evaluation) dropExcluded(members []*procAlias) {
	drop := map[int]bool{}
	for _, m := range members {
		drop[m.PID] = true
	}
	kept := e.excluded[:0]
	for _, c := range e.excluded {
		if !drop[c.PID] {
			kept = append(kept, c)
		}
	}
	e.excluded = kept
}

// procAlias keeps signatures short.
type procAlias = proc.Process
