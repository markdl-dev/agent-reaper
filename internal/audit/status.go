package audit

import (
	"sort"
	"time"
)

// Status is a plan's derived status (spec FR-007; data-model.md plan status).
type Status string

// Plan statuses.
const (
	StatusPending     Status = "pending"
	StatusExpired     Status = "expired"
	StatusApplied     Status = "applied"
	StatusInterrupted Status = "interrupted"
)

// PlanInfo is everything the ledger records about one plan.
type PlanInfo struct {
	ID          string
	Digest      string
	Kind        string
	SourcePlan  string
	Created     time.Time
	Expires     time.Time
	Refusals    int
	Started     bool
	Ended       bool
	Interrupted bool
	Intents     map[int]Record
	Outcomes    map[int]Record
}

// Status derives the plan's status at now. A started plan without an end is
// interrupted (reconciliation records it); started plans never return to
// pending, whatever the clock says.
func (p *PlanInfo) Status(now time.Time) Status {
	switch {
	case p.Interrupted || (p.Started && !p.Ended):
		return StatusInterrupted
	case p.Ended:
		return StatusApplied
	case now.After(p.Expires):
		return StatusExpired
	}
	return StatusPending
}

// Consumed reports whether an apply of the plan has begun.
func (p *PlanInfo) Consumed() bool { return p.Started || p.Interrupted }

// NeedsReconcile reports a started apply with neither an end nor an
// interruption record.
func (p *PlanInfo) NeedsReconcile() bool { return p.Started && !p.Ended && !p.Interrupted }

// Plans indexes the ledger by plan id. Only plans with a creation record
// appear; records for unknown plans are ignored here (they cannot make a plan
// usable).
func (lg *Log) Plans() map[string]*PlanInfo {
	out := map[string]*PlanInfo{}
	for _, r := range lg.Records {
		switch r.Type {
		case TypePlanCreated, TypeEscalationCreated:
			if _, dup := out[r.Plan]; dup {
				continue // a second creation record never resets a plan
			}
			out[r.Plan] = &PlanInfo{ID: r.Plan, Digest: r.Digest, Kind: r.Kind, SourcePlan: r.SourcePlan,
				Created: r.Time, Expires: *r.Expires, Intents: map[int]Record{}, Outcomes: map[int]Record{}}
			continue
		}
		p := out[r.Plan]
		if p == nil {
			continue
		}
		switch r.Type {
		case TypePlanRefused:
			p.Refusals++
		case TypeApplyStarted:
			p.Started = true
		case TypeApplyEnded:
			p.Ended = true
		case TypeInterrupted:
			p.Interrupted = true
		case TypeIntent:
			p.Intents[r.Member.PID] = r
		case TypeOutcome:
			p.Outcomes[r.Member.PID] = r
		}
	}
	return out
}

// PlanIDsInOrder returns created plan ids in ledger order.
func (lg *Log) PlanIDsInOrder() []string {
	var ids []string
	seen := map[string]bool{}
	for _, r := range lg.Records {
		if (r.Type == TypePlanCreated || r.Type == TypeEscalationCreated) && !seen[r.Plan] {
			seen[r.Plan] = true
			ids = append(ids, r.Plan)
		}
	}
	return ids
}

func sortedInts(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
