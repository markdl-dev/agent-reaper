package plan

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// EscalateRefused is a refused escalation request; it has been recorded in
// the ledger.
type EscalateRefused struct{ Reason string }

func (e *EscalateRefused) Error() string { return "refused: " + e.Reason }

// EscalateRequest describes an escalation (spec FR-033).
type EscalateRequest struct {
	SourceID    string
	Policy      *policy.Policy
	Now         func() time.Time
	User        audit.User
	ToolVersion string
	Platform    string
	// Identity reads a process's current identity (proc.ReadIdentity).
	Identity func(pid int) (*proc.LiveIdentity, error)
	// Capability reports whether escalation plans can be applied here
	// (exit/exec watching); a non-nil error is a recorded refusal.
	Capability func() error
}

func refRef(id string) string {
	if ValidID(id) {
		return id
	}
	if id == "" {
		return "(none)"
	}
	return "invalid-id:" + display.Path(id)
}

// Escalate creates a separate escalation plan from an applied cleanup plan,
// containing only survivors whose identity is unchanged, in trees without a
// raced or identity_mismatch outcome, and only for categories whose policy
// permits escalation (spec FR-033). It runs under the state lock; refusals
// are recorded and returned as *EscalateRefused.
func Escalate(sd *state.Dir, l *audit.Ledger, req EscalateRequest) (*Created, error) {
	lock, err := sd.Lock()
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	lg, err := l.Read()
	if err != nil {
		return nil, &LedgerError{Err: err}
	}
	if !lg.Intact() {
		return nil, &LedgerError{Problems: ProblemsOf(lg)}
	}
	store, err := OpenStore(sd)
	if err != nil {
		return nil, err
	}
	reconciled, err := l.Reconcile(lg, MembersFunc(lg, store))
	if err != nil {
		return nil, &LedgerError{Err: err}
	}
	refuse := func(reason string) (*Created, error) {
		reason = display.Path(reason)
		if err := l.Append(lg, audit.Record{Type: audit.TypePlanRefused, Plan: refRef(req.SourceID), Reason: "escalation refused: " + reason}); err != nil {
			return nil, &LedgerError{Err: err}
		}
		return nil, &EscalateRefused{Reason: reason}
	}
	if req.Capability != nil {
		if err := req.Capability(); err != nil {
			return refuse("capability unavailable: " + err.Error())
		}
	}
	if !ValidID(req.SourceID) {
		return refuse("invalid plan id")
	}
	pi := lg.Plans()[req.SourceID]
	if pi == nil {
		return refuse("no creation record for this plan in the audit ledger")
	}
	src, raw, err := store.Load(req.SourceID)
	if err != nil {
		return refuse("plan file unusable: " + err.Error())
	}
	switch {
	case Digest(raw) != pi.Digest:
		return refuse("plan file differs from its recorded digest")
	case src.Kind != KindCleanup:
		return refuse("an escalation plan cannot itself be escalated")
	case pi.Interrupted || !pi.Ended:
		return refuse(fmt.Sprintf("the source plan has no completed apply (status %s); only survivors of a completed apply can be escalated", pi.Status(req.Now())))
	}
	var trees []Tree
	var excluded []Candidate
	// gone reports whether a source member has really exited: decided by a
	// live identity probe (absent, zombie, or no longer the same process),
	// whatever outcome was recorded for it.
	gone := func(pm Member) bool {
		li, err := req.Identity(pm.Identity.PID)
		if errors.Is(err, proc.ErrGone) || (err == nil && li.State == proc.StateZombie) {
			return true
		}
		if err != nil {
			return false
		}
		ok, _ := pm.Identity.Match(li.PID, li.UID, li.PGID, li.StartTime, li.Exe, li.Comm)
		return !ok
	}
	for _, t := range src.Trees {
		byPID := map[int]Member{}
		for _, m := range t.Members {
			byPID[m.Identity.PID] = m
		}
		why := ""
		for _, c := range append([]policy.Category{t.Category}, memberCategories(t)...) {
			if !req.Policy.CategoryPolicy(c).Escalation {
				why = fmt.Sprintf("escalation is not permitted for category %s", c)
				break
			}
		}
		if why == "" {
			for _, m := range t.Members {
				if o := pi.Outcomes[m.Identity.PID].Outcome; o == audit.OutcomeRaced || o == audit.OutcomeIdentityMismatch {
					why = fmt.Sprintf("tree member %d was recorded %s", m.Identity.PID, o)
					break
				}
			}
		}
		esc := Tree{Category: t.Category, Root: t.Root, Runaway: t.Runaway}
		for _, m := range t.Members {
			pid := m.Identity.PID
			if pi.Outcomes[pid].Outcome != audit.OutcomeSurvived {
				continue
			}
			if why != "" {
				excluded = append(excluded, Candidate{PID: pid, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: audit.OutcomeSurvived, Reason: why})
				continue
			}
			live, err := req.Identity(pid)
			switch {
			case errors.Is(err, proc.ErrGone) || (err == nil && live.State == proc.StateZombie):
				excluded = append(excluded, Candidate{PID: pid, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: "gone", Reason: "exited since the stop request"})
				continue
			case err != nil:
				excluded = append(excluded, Candidate{PID: pid, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: audit.OutcomeSurvived, Reason: "identity could not be re-read: " + err.Error()})
				continue
			}
			if ok, why := m.Identity.Match(live.PID, live.UID, live.PGID, live.StartTime, live.Exe, live.Comm); !ok {
				excluded = append(excluded, Candidate{PID: pid, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: audit.OutcomeIdentityMismatch, Reason: "identity changed since the stop request: " + why})
				continue
			}
			mm := m
			if live.PPID != m.Identity.PPID {
				// Only reparenting to init caused by a planned parent's verified
				// exit is accepted; it is rebased so apply's ancestry check holds.
				parent, planned := byPID[m.Identity.PPID]
				if live.PPID != 1 || !planned || !gone(parent) {
					excluded = append(excluded, Candidate{PID: pid, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: audit.OutcomeRaced,
						Reason: fmt.Sprintf("parent changed from %d to %d since the stop request", m.Identity.PPID, live.PPID)})
					continue
				}
				mm.Identity.PPID = 1
			}
			mm.Reason = "survived the graceful stop request of plan " + src.ID
			esc.Members = append(esc.Members, mm)
		}
		esc.Members, excluded = withoutLiveOmittedDescendants(esc.Members, t, byPID, gone, pi.Outcomes, excluded)
		trees = append(trees, reroot(esc)...)
	}
	if len(trees) == 0 {
		var reasons []string
		for _, c := range excluded {
			reasons = append(reasons, fmt.Sprintf("%d: %s", c.PID, c.Reason))
		}
		if len(reasons) == 0 {
			reasons = []string{"the source plan has no survivors"}
		}
		return refuse("no survivors eligible for escalation (" + strings.Join(reasons, "; ") + ")")
	}
	sort.Slice(trees, func(i, j int) bool { return trees[i].Root < trees[j].Root }) // data-model.md: trees sorted by root pid
	now := req.Now().UTC()
	p := &Plan{
		V: 1, ID: NewID(now), Kind: KindEscalation, SourcePlan: src.ID, Created: now, Expires: now.Add(req.Policy.Cleanup.PlanExpiry),
		User: req.User, ToolVersion: req.ToolVersion, Platform: req.Platform, PolicyFingerprint: req.Policy.Fingerprint(),
		Overrides: display.Overrides(req.Policy.Overrides), Action: ActionForcedStop, Wait: Duration(req.Policy.Cleanup.Wait),
		Trees: trees, Excluded: excluded,
	}
	_, digest, err := store.Save(p)
	if err != nil {
		return nil, err
	}
	exp := p.Expires
	if err := l.Append(lg, audit.Record{Type: audit.TypeEscalationCreated, Plan: p.ID, Digest: digest, Kind: KindEscalation,
		Expires: &exp, SourcePlan: src.ID}); err != nil {
		return nil, &LedgerError{Err: err}
	}
	return &Created{Result: &Result{Plan: p, Excluded: excluded, Overrides: p.Overrides}, Plan: p, Digest: digest, Reconciled: reconciled}, nil
}

// withoutLiveOmittedDescendants drops every kept survivor that has a source
// tree descendant which is not part of the escalation and may still be alive
// (for example recorded denied or error). Apply would see that process as a
// new tree member and abandon the tree, so such survivors are excluded up
// front with a precise reason; exclusion repeats until stable.
func withoutLiveOmittedDescendants(kept []Member, t Tree, byPID map[int]Member, gone func(Member) bool, outcomes map[int]audit.Record, excluded []Candidate) ([]Member, []Candidate) {
	outcomeOrNone := func(pid int) string {
		if o := outcomes[pid].Outcome; o != "" {
			return o
		}
		return "no outcome"
	}
	in := map[int]bool{}
	for _, m := range kept {
		in[m.Identity.PID] = true
	}
	live := map[int]bool{} // omitted source members that may still be alive
	for _, m := range t.Members {
		if !in[m.Identity.PID] && !gone(m) {
			live[m.Identity.PID] = true
		}
	}
	ancestors := func(pid int) map[int]bool {
		out := map[int]bool{}
		for cur, ok := byPID[pid]; ok; cur, ok = byPID[cur.Identity.PPID] {
			if out[cur.Identity.PPID] {
				break // cycle guard
			}
			out[cur.Identity.PPID] = true
		}
		return out
	}
	for changed := true; changed; {
		changed = false
		for o := range live {
			for a := range ancestors(o) {
				if !in[a] {
					continue
				}
				in[a], live[a], changed = false, true, true
				m := byPID[a]
				excluded = append(excluded, Candidate{PID: a, Name: display.Name(m.Identity.Exe), Category: m.Category, Verdict: audit.OutcomeSurvived,
					Reason: fmt.Sprintf("its descendant %d (recorded %q) is not part of the escalation and may still be running", o, outcomeOrNone(o))})
			}
		}
	}
	var out []Member
	for _, m := range kept {
		if in[m.Identity.PID] {
			out = append(out, m)
		}
	}
	return out, excluded
}

// reroot splits a survivor-only tree into trees rooted at their first member:
// a survivor whose (possibly rebased) parent is not itself a survivor starts
// a new tree; others join their parent's tree. Members keep the source's
// root-first, breadth-first order, so parents precede children.
func reroot(t Tree) []Tree {
	if len(t.Members) == 0 {
		return nil
	}
	in := map[int]bool{}
	for _, m := range t.Members {
		in[m.Identity.PID] = true
	}
	rootOf := map[int]int{}
	var out []Tree
	index := map[int]int{} // root pid -> index in out
	for _, m := range t.Members {
		pid, parent := m.Identity.PID, m.Identity.PPID
		root := pid
		if in[parent] {
			root = rootOf[parent]
		}
		rootOf[pid] = root
		if root == pid {
			index[pid] = len(out)
			out = append(out, Tree{Category: t.Category, Root: pid, Runaway: t.Runaway && pid == t.Root})
		}
		i := index[root]
		out[i].Members = append(out[i].Members, m)
	}
	return out
}

func memberCategories(t Tree) []policy.Category {
	out := make([]policy.Category, 0, len(t.Members))
	for _, m := range t.Members {
		out = append(out, m.Category)
	}
	return out
}
