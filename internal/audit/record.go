// Package audit is agent-reaper's append-only, hash-chained audit ledger
// (spec FR-035…FR-041; research R6; data-model.md AuditRecord.*). Plan status
// is derived from the ledger only, so a damaged or missing ledger can make
// plans unusable but never re-usable.
package audit

import (
	"fmt"
	"regexp"
	"time"
)

// Record types (data-model.md AuditRecord.type).
const (
	TypePlanCreated       = "plan-created"
	TypeEscalationCreated = "escalation-created"
	TypePlanRefused       = "plan-refused"
	TypeApplyStarted      = "apply-started"
	TypeIntent            = "intent"
	TypeOutcome           = "outcome"
	TypeApplyEnded        = "apply-ended"
	TypeInterrupted       = "interrupted"
)

// Outcomes (spec FR-037; data-model.md AuditRecord.outcome).
const (
	OutcomeDone             = "done"
	OutcomeGone             = "gone"
	OutcomeDenied           = "denied"
	OutcomeRaced            = "raced"
	OutcomeIdentityMismatch = "identity_mismatch"
	OutcomeSurvived         = "survived"
	OutcomeSkipped          = "skipped"
	OutcomeError            = "error"
	OutcomeInterrupted      = "interrupted"
)

// AllOutcomes lists the outcome vocabulary in display order.
var AllOutcomes = []string{OutcomeDone, OutcomeGone, OutcomeDenied, OutcomeRaced, OutcomeIdentityMismatch,
	OutcomeSurvived, OutcomeSkipped, OutcomeError, OutcomeInterrupted}

// Plan kinds (data-model.md AuditRecord.kind).
const (
	KindCleanup    = "cleanup"
	KindEscalation = "escalation"
)

// Signals named in intent records (data-model.md AuditRecord.signal).
const (
	SignalTerm = "TERM"
	SignalKill = "KILL"
)

var validTypes = map[string]bool{TypePlanCreated: true, TypeEscalationCreated: true, TypePlanRefused: true,
	TypeApplyStarted: true, TypeIntent: true, TypeOutcome: true, TypeApplyEnded: true, TypeInterrupted: true}

var validOutcomes = func() map[string]bool {
	m := map[string]bool{}
	for _, o := range AllOutcomes {
		m[o] = true
	}
	return m
}()

// ValidOutcome reports whether o is in the outcome vocabulary.
func ValidOutcome(o string) bool { return validOutcomes[o] }

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// User identifies who acted (data-model.md AuditRecord.user).
type User struct {
	UID  int    `json:"uid"`
	Name string `json:"name"`
}

// Member is a redacted target identity (data-model.md AuditRecord.member).
type Member struct {
	PID      int       `json:"pid"`
	Start    time.Time `json:"start"`
	UID      int       `json:"uid"`
	Exe      string    `json:"exe"`
	Comm     string    `json:"comm"`
	Category string    `json:"category"`
}

// Record is one ledger line (data-model.md AuditRecord.*).
type Record struct {
	V          int            `json:"v"`
	Seq        int64          `json:"seq"`
	Time       time.Time      `json:"time"`
	User       User           `json:"user"`
	Prev       string         `json:"prev"`
	Type       string         `json:"type"`
	Plan       string         `json:"plan,omitempty"`
	Digest     string         `json:"digest,omitempty"`
	Kind       string         `json:"kind,omitempty"`
	Expires    *time.Time     `json:"expires,omitempty"`
	SourcePlan string         `json:"source_plan,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Member     *Member        `json:"member,omitempty"`
	Signal     string         `json:"signal,omitempty"`
	Outcome    string         `json:"outcome,omitempty"`
	Missing    []int          `json:"missing,omitempty"`
	Counts     map[string]int `json:"counts,omitempty"`
}

// validate checks the type-specific shape of a record body (not seq/prev).
func (r *Record) validate() error {
	if !validTypes[r.Type] {
		return fmt.Errorf("unknown record type %q", r.Type)
	}
	if r.Plan == "" { // every record type names its plan (refusals: the requested id)
		return fmt.Errorf("%s record without plan", r.Type)
	}
	switch r.Type {
	case TypePlanCreated, TypeEscalationCreated:
		if !hex64.MatchString(r.Digest) {
			return fmt.Errorf("%s record with invalid digest", r.Type)
		}
		if r.Expires == nil {
			return fmt.Errorf("%s record without expiry", r.Type)
		}
		want := KindCleanup
		if r.Type == TypeEscalationCreated {
			want = KindEscalation
			if r.SourcePlan == "" {
				return fmt.Errorf("escalation-created record without source plan")
			}
		}
		if r.Kind != want {
			return fmt.Errorf("%s record with kind %q", r.Type, r.Kind)
		}
	case TypePlanRefused:
		if r.Reason == "" {
			return fmt.Errorf("plan-refused record without reason")
		}
	case TypeIntent:
		if r.Member == nil || r.Member.PID <= 0 {
			return fmt.Errorf("intent record without member")
		}
		if r.Signal != SignalTerm && r.Signal != SignalKill {
			return fmt.Errorf("intent record with signal %q", r.Signal)
		}
	case TypeOutcome:
		if r.Member == nil || r.Member.PID <= 0 {
			return fmt.Errorf("outcome record without member")
		}
		if !validOutcomes[r.Outcome] {
			return fmt.Errorf("outcome record with unknown outcome %q", r.Outcome)
		}
	case TypeApplyEnded, TypeInterrupted:
		// Empty counts / missing lists are valid (omitted when empty).
		for o := range r.Counts {
			if !validOutcomes[o] {
				return fmt.Errorf("apply-ended record counts unknown outcome %q", o)
			}
		}
	}
	return nil
}
