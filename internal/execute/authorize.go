package execute

import (
	"fmt"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

// Request is the operator's apply request.
type Request struct {
	PlanID string
	Digest string
}

// Env is the context authorization checks against.
type Env struct {
	Now      time.Time
	UID      int
	Policy   *policy.Policy
	WatchErr error // non-nil when exit/exec watching is unavailable
}

// Authorized is a plan that passed every check.
type Authorized struct {
	Plan   *plan.Plan
	Raw    []byte
	Digest string
	Info   *audit.PlanInfo
}

// Authorize decides whether the whole plan may be applied (spec FR-020,
// FR-021; H24). It returns either the authorized plan or a refusal reason,
// never both. The ledger view must be intact and read under the state lock.
func Authorize(lg *audit.Log, store *plan.Store, req Request, env Env) (*Authorized, string) {
	if !plan.ValidID(req.PlanID) {
		return nil, "invalid plan id"
	}
	pi := lg.Plans()[req.PlanID]
	if pi == nil {
		return nil, "no creation record for this plan in the audit ledger"
	}
	p, raw, err := store.Load(req.PlanID)
	if err != nil {
		return nil, "plan file unusable: " + err.Error()
	}
	digest := plan.Digest(raw)
	switch {
	case digest != pi.Digest:
		return nil, "plan file differs from its recorded digest"
	case req.Digest == "":
		return nil, "the plan digest is required (--digest <digest shown in the preview>)"
	case req.Digest != digest:
		return nil, "the supplied digest does not match the plan (the full digest is required)"
	case pi.Ended:
		return nil, "plan already applied"
	case pi.Consumed():
		return nil, "plan was interrupted and is never resumed"
	case env.Now.Before(p.Created):
		return nil, "current time is before the plan's creation time"
	case env.Now.After(p.Expires) || env.Now.After(pi.Expires):
		return nil, fmt.Sprintf("plan expired at %s", p.Expires.UTC().Format(time.RFC3339))
	case p.User.UID != env.UID:
		return nil, "plan was created by a different user"
	case p.PolicyFingerprint != env.Policy.Fingerprint():
		return nil, "policy changed since the plan was created"
	case p.Kind == plan.KindCleanup && p.Action != plan.ActionGracefulStop:
		return nil, "a cleanup plan may only request graceful stops"
	case p.Kind == plan.KindEscalation && p.Action != plan.ActionForcedStop:
		return nil, "an escalation plan must request forced termination"
	case p.Kind != plan.KindCleanup && p.Kind != plan.KindEscalation:
		return nil, "unknown plan kind"
	}
	if p.Kind == plan.KindEscalation {
		// FR-033/FR-034: forced termination only for survivors of a completed
		// apply, in categories that permit escalation.
		src := lg.Plans()[p.SourcePlan]
		if src == nil || src.Kind != plan.KindCleanup || src.Interrupted || !src.Ended || pi.SourcePlan != p.SourcePlan {
			return nil, "the escalation's source plan has no completed apply recorded"
		}
		for _, c := range p.Categories() {
			if !env.Policy.CategoryPolicy(c).Escalation {
				return nil, fmt.Sprintf("escalation is not permitted for category %s", c)
			}
		}
	}
	for _, c := range p.Categories() {
		if m := env.Policy.CategoryPolicy(c).Mode; m != policy.ModeApply {
			return nil, fmt.Sprintf("category %s is in %s mode; apply requires apply mode", c, m)
		}
	}
	if env.WatchErr != nil {
		return nil, "capability unavailable: " + env.WatchErr.Error()
	}
	return &Authorized{Plan: p, Raw: raw, Digest: digest, Info: pi}, ""
}
