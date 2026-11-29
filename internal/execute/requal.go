package execute

import (
	"fmt"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// sample is one apply-time observation.
type sample struct {
	snap   *proc.Snapshot
	normal *classify.Result
	ignore *classify.Result
	files  map[int]int
}

// sameIdentity compares a live observation with the plan snapshot (spec
// FR-025): pid, start time, owner, executable, command name and process
// group. Ancestry is checked separately (FR-028).
func sameIdentity(want plan.Identity, pid, uid, pgid int, startEq bool, exe, comm string) (bool, string) {
	switch {
	case pid != want.PID:
		return false, "process id differs"
	case !startEq:
		return false, "start time differs (process id reused)"
	case uid != want.UID:
		return false, "owner differs"
	case exe == "" || !want.MatchesExe(exe):
		return false, "executable differs or cannot be read"
	case !want.MatchesComm(comm):
		return false, "command name differs (program replaced)"
	case pgid != want.PGID:
		return false, "process group differs"
	}
	return true, ""
}

// requalify checks a member against current policy in one sample (FR-026):
// still an orphan candidate (activity ignored only for a runaway tree), and
// every category of the tree and member in apply mode.
func requalify(pol *policy.Policy, t plan.Tree, m plan.Member, s sample) string {
	for _, c := range []policy.Category{t.Category, m.Category} {
		if mode := pol.CategoryPolicy(c).Mode; mode != policy.ModeApply {
			return fmt.Sprintf("category %s is now in %s mode", c, mode)
		}
	}
	r := s.normal
	if t.Runaway {
		r = s.ignore
	}
	it := r.Items[m.Identity.PID]
	if it == nil {
		return "not observed in an apply-time sample"
	}
	if it.Verdict != taxonomy.VerdictOrphanCandidate {
		return fmt.Sprintf("no longer eligible (%s: %s)", it.Verdict, it.Reason)
	}
	// The member's current category must still be the planned one and in
	// apply mode: recognition can change between planning and applying.
	role := it.Role
	if it.Inherited {
		role = taxonomy.RoleNone
	}
	treeCat := t.Category
	if t.Runaway {
		treeCat = policy.CategoryRunaways
	}
	cur, ok := policy.CategoryOf(role, treeCat)
	if !ok {
		return fmt.Sprintf("no longer has a cleanup category (role %s)", it.Role)
	}
	if cur != m.Category {
		return fmt.Sprintf("category changed from %s to %s", m.Category, cur)
	}
	if mode := pol.CategoryPolicy(cur).Mode; mode != policy.ModeApply {
		return fmt.Sprintf("category %s is now in %s mode", cur, mode)
	}
	return ""
}

// runawayCriteria returns the threshold criteria a runaway root exceeds in
// one sample ("rss", "cpu", "open").
func runawayCriteria(pol *policy.Policy, s sample, pid int) map[string]bool {
	c := pol.Cleanup
	out := map[string]bool{}
	p := s.snap.Processes[pid]
	if p == nil {
		return out
	}
	if p.RSSKiB != nil && *p.RSSKiB > c.RunawayRSSMiB*1024 {
		out["rss"] = true
	}
	if p.CPUPercent != nil && *p.CPUPercent > c.RunawayCPUPercent {
		out["cpu"] = true
	}
	if n, ok := s.files[pid]; ok && n > c.RunawayOpenFiles {
		out["open"] = true
	}
	return out
}

// runawaySustained reports whether a runaway root still exceeds one common
// threshold in every apply-time sample (FR-026 for runaways).
func runawaySustained(pol *policy.Policy, samples []sample, pid int) (bool, string) {
	var common map[string]bool
	for i, s := range samples {
		here := runawayCriteria(pol, s, pid)
		if i == 0 {
			common = here
		} else {
			for k := range common {
				if !here[k] {
					delete(common, k)
				}
			}
		}
		if len(common) == 0 {
			return false, fmt.Sprintf("no longer exceeds a runaway threshold (sample %d of %d)", i+1, len(samples))
		}
	}
	keys := make([]string, 0, len(common))
	for k := range common {
		keys = append(keys, k)
	}
	return true, strings.Join(keys, ",")
}
