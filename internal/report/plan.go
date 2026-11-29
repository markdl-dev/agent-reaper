package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

// PlanResultSchema identifies the plan command's JSON document.
const PlanResultSchema = "agent-reaper/plan-result/v1"

// ApplyAvailability says whether this build can apply plans and, if not, why.
type ApplyAvailability struct {
	Available bool
	Reason    string
}

// PlanSummary is the JSON view of a saved plan.
type PlanSummary struct {
	ID      string      `json:"id"`
	Digest  string      `json:"digest"`
	Kind    string      `json:"kind"`
	Created time.Time   `json:"created"`
	Expires time.Time   `json:"expires"`
	Status  string      `json:"status"`
	Trees   []plan.Tree `json:"trees"`
}

// PlanResult is the plan command's JSON document (contracts/cli.md).
type PlanResult struct {
	Schema       string                  `json:"schema"`
	Plan         *PlanSummary            `json:"plan"`
	ReportOnly   []plan.Candidate        `json:"report_only"`
	Excluded     []plan.Candidate        `json:"excluded"`
	Runaway      []plan.RunawayCandidate `json:"runaway_candidates"`
	Overrides    []policy.Override       `json:"overrides"`
	Samples      int                     `json:"stability_samples"`
	ApplyCommand string                  `json:"apply_command,omitempty"`
	ApplyNote    string                  `json:"apply_note,omitempty"`
	Reconciled   int                     `json:"reconciled_interrupted"`
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// applyLine returns the exact apply command when every plan category is in
// apply mode and apply is available; otherwise an explanatory note.
func applyLine(c *plan.Created, pol *policy.Policy, av ApplyAvailability) (cmd, note string) {
	if c.Plan == nil {
		return "", ""
	}
	if !av.Available {
		return "", "apply is not available in this build: " + av.Reason
	}
	var notApply []string
	for _, cat := range c.Plan.Categories() {
		if m := pol.CategoryPolicy(cat).Mode; m != policy.ModeApply {
			notApply = append(notApply, fmt.Sprintf("%s (%s)", cat, m))
		}
	}
	if len(notApply) > 0 {
		return "", "not applicable until these categories are in apply mode: " + strings.Join(notApply, ", ")
	}
	return fmt.Sprintf("agent-reaper apply %s --digest %s", c.Plan.ID, c.Digest), ""
}

// BuildPlanResult assembles the JSON document.
func BuildPlanResult(c *plan.Created, pol *policy.Policy, av ApplyAvailability) PlanResult {
	r := c.Result
	out := PlanResult{Schema: PlanResultSchema, ReportOnly: orEmpty(r.ReportOnly), Excluded: orEmpty(r.Excluded),
		Runaway: orEmpty(r.Runaway), Overrides: orEmpty(r.Overrides), Samples: r.Samples, Reconciled: c.Reconciled}
	if c.Plan != nil {
		out.Plan = &PlanSummary{ID: c.Plan.ID, Digest: c.Digest, Kind: c.Plan.Kind, Created: c.Plan.Created,
			Expires: c.Plan.Expires, Status: string(audit.StatusPending), Trees: c.Plan.Trees}
	}
	out.ApplyCommand, out.ApplyNote = applyLine(c, pol, av)
	return out
}

// WritePlanJSON writes the plan command's JSON document.
func WritePlanJSON(w io.Writer, c *plan.Created, pol *policy.Policy, av ApplyAvailability) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(BuildPlanResult(c, pol, av))
}

func candidateLines(w io.Writer, title string, cs []plan.Candidate) {
	if len(cs) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s:\n", title)
	for _, c := range cs {
		cat := string(c.Category)
		if cat == "" {
			cat = "-"
		}
		fmt.Fprintf(w, "  %7d  %-24s %-12s %-16s %s\n", c.PID, trunc(c.Name, 24), cat, c.Verdict, c.Reason)
	}
}

func writeTrees(w io.Writer, trees []plan.Tree) {
	for _, t := range trees {
		kind := ""
		if t.Runaway {
			kind = " (runaway)"
		}
		fmt.Fprintf(w, "\n  tree %d — %s%s, %d member(s)\n", t.Root, t.Category, kind, len(t.Members))
		for _, m := range t.Members {
			fmt.Fprintf(w, "    %7d  %-24s %-12s %s\n", m.Identity.PID, trunc(display.Name(m.Identity.Exe), 24), m.Category, m.Reason)
			if facts := evidenceFacts(m.Evidence); facts != "" {
				fmt.Fprintf(w, "             evidence: %s\n", facts)
			}
		}
		for i, ms := range t.Measurements {
			fmt.Fprintf(w, "    sample %d: %s\n", i+1, measurementText(ms))
		}
	}
}

// evidenceFacts joins a member's supporting evidence for the preview.
func evidenceFacts(ev []classify.Evidence) string {
	var facts []string
	for _, e := range ev {
		if e.Effect == classify.Supports {
			facts = append(facts, displayPath(e.Fact))
		}
	}
	return strings.Join(facts, "; ")
}

func measurementText(m plan.Measurement) string {
	var parts []string
	if m.RSSKiB != nil {
		parts = append(parts, "rss "+fmtRSS(m.RSSKiB))
	} else {
		parts = append(parts, "rss ?")
	}
	if m.CPUPercent != nil {
		parts = append(parts, fmt.Sprintf("cpu %.1f%%", *m.CPUPercent))
	} else {
		parts = append(parts, "cpu ?")
	}
	if m.OpenFiles != nil {
		parts = append(parts, fmt.Sprintf("open files %d", *m.OpenFiles))
	} else {
		parts = append(parts, "open files unobservable")
	}
	if len(m.Exceeded) > 0 {
		parts = append(parts, "exceeds "+strings.Join(m.Exceeded, ", "))
	}
	return strings.Join(parts, ", ")
}

// WritePlanPreview writes the human-readable plan preview.
func WritePlanPreview(out io.Writer, c *plan.Created, pol *policy.Policy, av ApplyAvailability) error {
	ew := &errWriter{w: out}
	w := io.Writer(ew)
	if banner := OverrideBanner(pol); banner != "" {
		fmt.Fprint(w, banner)
	}
	if c.Reconciled > 0 {
		fmt.Fprintf(w, "note: recorded %d interrupted apply run(s) as interrupted (never resumed)\n", c.Reconciled)
	}
	r := c.Result
	if c.Plan == nil {
		fmt.Fprintf(w, "No eligible targets: no plan saved (%d stability samples).\n", r.Samples)
	} else {
		p := c.Plan
		fmt.Fprintf(w, "Plan %s (%s)\n", p.ID, p.Kind)
		fmt.Fprintf(w, "  digest:  %s\n", c.Digest)
		fmt.Fprintf(w, "  expires: %s (%s UTC)\n", p.Expires.Local().Format(time.RFC3339), p.Expires.UTC().Format("2006-01-02 15:04:05"))
		fmt.Fprintf(w, "  policy:  %s (fingerprint %s…)\n", displayPath(pol.Source), p.PolicyFingerprint[:12])
		fmt.Fprintf(w, "  action:  %s, wait up to %s; %d stability samples\n", p.Action, time.Duration(p.Wait), r.Samples)
		if p.SourcePlan != "" {
			fmt.Fprintf(w, "  source:  %s (escalation: forced termination of its survivors)\n", p.SourcePlan)
		}
		writeTrees(w, p.Trees)
	}
	var unselected []plan.RunawayCandidate
	for _, rc := range r.Runaway {
		if !rc.Selected {
			unselected = append(unselected, rc)
		}
	}
	if len(unselected) > 0 {
		fmt.Fprintln(w, "\nRunaway candidates (not planned; name them with --runaway <pid>):")
		for _, rc := range unselected {
			fmt.Fprintf(w, "  %7d  %s\n", rc.PID, rc.Name)
			for i, ms := range rc.Measurements {
				fmt.Fprintf(w, "           sample %d: %s\n", i+1, measurementText(ms))
			}
		}
	}
	candidateLines(w, "Report-only candidates (category mode report)", r.ReportOnly)
	candidateLines(w, "Excluded", r.Excluded)
	cmd, note := applyLine(c, pol, av)
	switch {
	case cmd != "":
		fmt.Fprintf(w, "\nTo apply exactly this plan:\n  %s\n", cmd)
	case note != "":
		fmt.Fprintf(w, "\n%s\n", note)
	}
	return ew.err
}

// PlanRow is one line of `plan list`.
type PlanRow struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind,omitempty"`
	Status  string    `json:"status"`
	Created time.Time `json:"created,omitempty"`
	Expires time.Time `json:"expires,omitempty"`
	Trees   int       `json:"trees"`
	Members int       `json:"members"`
	Note    string    `json:"note,omitempty"`
}

// WritePlanList writes `plan list` output.
func WritePlanList(out io.Writer, rows []PlanRow, asJSON bool) error {
	ew := &errWriter{w: out}
	w := io.Writer(ew)
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"schema": "agent-reaper/plan-list/v1", "plans": orEmpty(rows)})
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "No saved plans.")
		return ew.err
	}
	fmt.Fprintf(w, "%-34s %-11s %-12s %-20s %6s %8s  %s\n", "PLAN", "KIND", "STATUS", "EXPIRES (UTC)", "TREES", "MEMBERS", "NOTE")
	for _, r := range rows {
		exp := ""
		if !r.Expires.IsZero() {
			exp = r.Expires.UTC().Format("2006-01-02 15:04:05")
		}
		fmt.Fprintf(w, "%-34s %-11s %-12s %-20s %6d %8d  %s\n", trunc(r.ID, 34), r.Kind, r.Status, exp, r.Trees, r.Members, r.Note)
	}
	return ew.err
}

// WritePlanShow writes one saved plan.
func WritePlanShow(out io.Writer, p *plan.Plan, digest string, status string, asJSON bool) error {
	ew := &errWriter{w: out}
	w := io.Writer(ew)
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"schema": "agent-reaper/plan-show/v1", "digest": digest, "status": status, "plan": p})
	}
	fmt.Fprintf(w, "Plan %s (%s) — %s\n", p.ID, p.Kind, status)
	fmt.Fprintf(w, "  digest:  %s\n", digest)
	fmt.Fprintf(w, "  created: %s UTC\n", p.Created.UTC().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(w, "  expires: %s UTC\n", p.Expires.UTC().Format("2006-01-02 15:04:05"))
	fmt.Fprintf(w, "  action:  %s, wait up to %s\n", p.Action, time.Duration(p.Wait))
	if p.SourcePlan != "" {
		fmt.Fprintf(w, "  source:  %s\n", p.SourcePlan)
	}
	writeTrees(w, p.Trees)
	candidateLines(w, "Report-only candidates", p.ReportOnly)
	candidateLines(w, "Excluded", p.Excluded)
	return ew.err
}

// WriteUntrustedPlan reports a plan file that cannot be trusted (invalid, or
// still being created) without rendering any of its contents.
func WriteUntrustedPlan(out io.Writer, id, status, note string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"schema": "agent-reaper/plan-show/v1", "id": id, "status": status, "note": note, "plan": nil})
	}
	_, err := fmt.Fprintf(out, "Plan %s — %s: %s\nIts contents are not shown because they cannot be trusted.\n", id, status, note)
	return err
}

// WriteInvalidPlan is WriteUntrustedPlan with status "invalid".
func WriteInvalidPlan(out io.Writer, id, note string, asJSON bool) error {
	return WriteUntrustedPlan(out, id, "invalid", note, asJSON)
}
