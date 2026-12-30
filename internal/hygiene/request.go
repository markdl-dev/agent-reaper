package hygiene

import "time"

// Evidence is the result of trusted local checks, never a wire format.
// Even a successful review does not establish persistence or reserve delivery.
type Evidence struct {
	RecordOwner, ObservedOwner, RouteOwner          string
	Fresh, Complete, Shared                         bool
	Idle, ProtectedRootsExcluded, IdentityUnchanged bool
	RouteAuthenticated, Authorized                  bool
}

func (e Evidence) Withheld() string {
	switch {
	case !e.Complete || !e.Fresh || e.Shared || e.RecordOwner == "" || e.RecordOwner != e.ObservedOwner:
		return "unknown owner or incomplete evidence: review locally"
	case !e.Idle || !e.ProtectedRootsExcluded || !e.IdentityUnchanged:
		return "active, protected or changed: preserve and rescan"
	case !e.RouteAuthenticated || e.RouteOwner != e.RecordOwner:
		return "no verified owner route: review locally"
	case !e.Authorized:
		return "review the exact request before authorizing"
	}
	return ""
}

type Stage string

const (
	Delivered    Stage = "delivered"
	Acknowledged Stage = "acknowledged"
	Deferred     Stage = "deferred"
	Refused      Stage = "refused"
	Claimed      Stage = "completion-claimed"
)

type Request struct {
	Volume            uint64
	Candidate         string
	Baseline          time.Time
	Owner, ID         string
	Updated, Deadline time.Time
	State             Stage
	Sequence          uint64
}

// Reply represents the local result of a transport check. Authentication
// must come from the verified peer, never from a field in a received message.
type Reply struct {
	Owner, ID     string
	Authenticated bool
	Sequence      uint64
	State         Stage
}

// Accept applies a single ordered reply using local receipt time.
func (r *Request) Accept(m Reply, now time.Time) bool {
	if !m.Authenticated || r.Owner == "" || r.ID == "" || m.Owner != r.Owner || m.ID != r.ID ||
		m.Sequence == 0 || m.Sequence != r.Sequence+1 || r.Updated.IsZero() || !now.After(r.Updated) || !now.Before(r.Deadline) {
		return false
	}
	switch r.State {
	case Delivered:
		if m.State != Acknowledged && m.State != Refused && m.State != Deferred {
			return false
		}
	case Acknowledged:
		if m.State != Deferred && m.State != Refused && m.State != Claimed {
			return false
		}
	case Deferred:
		if m.State != Refused && m.State != Claimed {
			return false
		}
	default:
		return false
	}
	r.State, r.Sequence, r.Updated = m.State, m.Sequence, now
	return true
}

func (r Request) FollowUp(now time.Time) string {
	switch {
	case r.State == Refused:
		return "request refused: review alternatives locally"
	case !now.Before(r.Deadline):
		return "deadline reached: recheck pressure and review locally"
	case r.State == Claimed:
		return "remeasure the candidate and filesystem independently"
	}
	return ""
}

// Measurement is collected independently of a reply. Quarantined is the
// portion of the reduction accounted for by same-volume moves. A missing
// measurement must never be represented as a complete zero reading.
type Measurement struct {
	Candidate                         string
	Removed                           int64 // confirmed separately, never inferred from free space
	Volume                            uint64
	CapacityAt, At                    time.Time // capacity observation, then scan completion
	Allocated, Available, Quarantined int64
	Complete, Uncertain               bool
}

type Assessment struct {
	Comparable, Verified bool
	FreeDelta            int64
}

// Assess checks the claim only. F03 recovery is separately required for closure.
func (r Request) Assess(before, after Measurement) Assessment {
	if !before.Complete || !after.Complete || before.Volume == 0 || before.Volume != after.Volume ||
		r.Volume != before.Volume || r.Candidate == "" || before.Candidate != r.Candidate || after.Candidate != r.Candidate ||
		!r.Baseline.Equal(before.At) || after.Removed < 0 ||
		!orderedMeasurements(before.CapacityAt, before.At, after.CapacityAt, after.At) || before.Available < 0 || after.Available < 0 ||
		before.Allocated < 0 || after.Allocated < 0 || after.Quarantined < 0 {
		return Assessment{}
	}
	delta := after.Available - before.Available
	return Assessment{Comparable: true, FreeDelta: delta, Verified: r.State == Claimed &&
		!r.Updated.IsZero() && before.At.Before(r.Updated) && after.CapacityAt.After(r.Updated) &&
		after.At.Before(r.Deadline) && !before.Uncertain && !after.Uncertain &&
		delta > 0 && after.Removed > 0 && before.Allocated-after.Allocated >= after.Removed &&
		before.Allocated-after.Allocated-after.Removed >= after.Quarantined}
}

// Each capacity reading precedes or coincides with its scan completion.
// The second reading must come strictly after the entire baseline scan.
func orderedMeasurements(first, firstEnd, second, secondEnd time.Time) bool {
	return !first.IsZero() && !firstEnd.IsZero() && !second.IsZero() && !secondEnd.IsZero() &&
		!first.After(firstEnd) && second.After(firstEnd) && !second.After(secondEnd)
}
