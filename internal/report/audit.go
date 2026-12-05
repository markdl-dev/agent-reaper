package report

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/plan"
)

// AuditSchema identifies the audit command's JSON document.
const AuditSchema = "agent-reaper/audit/v1"

// AuditFilter selects records (spec FR-041).
type AuditFilter struct {
	Plan     string
	Since    *time.Time
	Until    *time.Time
	Outcomes []string
}

func (f AuditFilter) include(r audit.Record) bool {
	switch {
	case f.Plan != "" && r.Plan != f.Plan && r.SourcePlan != f.Plan:
		return false
	case f.Since != nil && r.Time.Before(*f.Since):
		return false
	case f.Until != nil && r.Time.After(*f.Until):
		return false
	case len(f.Outcomes) > 0 && !matchesOutcome(r, f.Outcomes):
		return false
	}
	return true
}

// matchesOutcome reports whether r carries one of the outcomes; interruption
// reconciliation records count as outcome "interrupted".
func matchesOutcome(r audit.Record, outcomes []string) bool {
	switch r.Type {
	case audit.TypeOutcome:
		return slices.Contains(outcomes, r.Outcome)
	case audit.TypeInterrupted:
		return slices.Contains(outcomes, audit.OutcomeInterrupted)
	}
	return false
}

// AuditDoc is the audit command's JSON document.
type AuditDoc struct {
	Schema     string          `json:"schema"`
	Records    []audit.Record  `json:"records"`
	Problems   []audit.Problem `json:"problems"`
	InProgress bool            `json:"in_progress"`
}

// auditRecordView redacts record text fields for output (they were redacted
// when written; this protects against operator-edited ledgers too).
func auditRecordView(r audit.Record) audit.Record {
	r.Reason = displayPath(r.Reason)
	if r.Plan != "" && !plan.ValidID(r.Plan) {
		r.Plan = displayPath(r.Plan) // plan ids from an edited ledger are untrusted
	}
	if r.SourcePlan != "" && !plan.ValidID(r.SourcePlan) {
		r.SourcePlan = displayPath(r.SourcePlan)
	}
	if r.Member != nil {
		m := *r.Member
		m.Exe, m.Comm, m.Category = displayPath(m.Exe), displayPath(m.Comm), displayPath(m.Category)
		r.Member = &m
	}
	r.User.Name = displayPath(r.User.Name)
	r.Kind, r.Signal, r.Outcome, r.Digest = displayPath(r.Kind), displayPath(r.Signal), displayPath(r.Outcome), displayPath(r.Digest)
	counts := make(map[string]int, len(r.Counts))
	for k, v := range r.Counts {
		counts[displayPath(k)] = v
	}
	if r.Counts != nil {
		r.Counts = counts
	}
	return r
}

// BuildAuditDoc builds the audit document: the records selected by f and
// the integrity problems, all redacted for output. The dashboard renders the
// same document (spec 004).
func BuildAuditDoc(lg *audit.Log, f AuditFilter, problems []audit.Problem, inProgress bool) AuditDoc {
	// Problem messages can quote raw ledger content; redact them like records.
	clean := make([]audit.Problem, len(problems))
	for i, p := range problems {
		clean[i] = audit.Problem{Line: p.Line, Msg: displayPath(p.Msg)}
	}
	var recs []audit.Record
	for _, r := range lg.Records {
		if f.include(r) {
			recs = append(recs, auditRecordView(r))
		}
	}
	return AuditDoc{Schema: AuditSchema, Records: orEmpty(recs), Problems: orEmpty(clean), InProgress: inProgress}
}

// WriteAudit renders the ledger records selected by f plus integrity problems.
func WriteAudit(out io.Writer, lg *audit.Log, f AuditFilter, problems []audit.Problem, inProgress bool, asJSON bool) error {
	ew := &errWriter{w: out}
	w := io.Writer(ew)
	doc := BuildAuditDoc(lg, f, problems, inProgress)
	recs, problems := doc.Records, doc.Problems
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if len(recs) == 0 {
		fmt.Fprintln(w, "No audit records.")
	}
	for _, r := range recs {
		fmt.Fprintf(w, "%6d  %s  %-10s %-18s %s\n", r.Seq, r.Time.UTC().Format("2006-01-02 15:04:05.000"), userLabel(r.User), r.Type, auditDetail(r))
	}
	for _, p := range problems {
		fmt.Fprintf(w, "ledger: line %d: %s\n", p.Line, p.Msg)
	}
	if inProgress {
		fmt.Fprintln(w, "ledger: last line: write in progress (another command holds the state lock)")
	}
	return ew.err
}

func userLabel(u audit.User) string {
	if u.Name != "" {
		return displayPath(u.Name)
	}
	return fmt.Sprintf("uid:%d", u.UID)
}

// AuditDetail is the detail text `audit` prints for a record (plan,
// digest and expiry, member and outcome, counts, missing members, reason);
// the dashboard shows the same text (spec 004).
func AuditDetail(r audit.Record) string { return auditDetail(r) }

func auditDetail(r audit.Record) string {
	var parts []string
	if r.Plan != "" {
		parts = append(parts, "plan "+r.Plan)
	}
	switch r.Type {
	case audit.TypePlanCreated, audit.TypeEscalationCreated:
		parts = append(parts, "digest "+r.Digest)
		if r.Expires != nil {
			parts = append(parts, "expires "+r.Expires.UTC().Format("2006-01-02 15:04:05"))
		}
		if r.SourcePlan != "" {
			parts = append(parts, "source "+r.SourcePlan)
		}
	case audit.TypeIntent:
		if r.Member != nil {
			parts = append(parts, fmt.Sprintf("%s → %d (%s, %s)", r.Signal, r.Member.PID, r.Member.Comm, r.Member.Category))
		}
	case audit.TypeOutcome:
		if r.Member != nil {
			parts = append(parts, fmt.Sprintf("%d (%s, %s): %s", r.Member.PID, r.Member.Comm, r.Member.Category, r.Outcome))
		}
	case audit.TypeInterrupted:
		parts = append(parts, fmt.Sprintf("members without outcome: %v", r.Missing))
	case audit.TypeApplyEnded:
		var cs []string
		for _, o := range audit.AllOutcomes {
			if n := r.Counts[o]; n > 0 {
				cs = append(cs, fmt.Sprintf("%s=%d", o, n))
			}
		}
		parts = append(parts, "counts "+strings.Join(cs, " "))
	}
	if r.Reason != "" {
		parts = append(parts, "reason: "+r.Reason)
	}
	return strings.Join(parts, "; ")
}
