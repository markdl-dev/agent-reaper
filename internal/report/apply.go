package report

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/execute"
)

// ApplyResultSchema identifies the apply command's JSON document.
const ApplyResultSchema = "agent-reaper/apply-result/v1"

type applyDoc struct {
	Schema    string                 `json:"schema"`
	Plan      string                 `json:"plan"`
	Completed bool                   `json:"completed"`
	Members   []execute.MemberResult `json:"members"`
	Counts    map[string]int         `json:"counts"`
	Refused   string                 `json:"refused,omitempty"`
}

// WriteApply renders a completed (or partially recorded) apply.
func WriteApply(out io.Writer, res *execute.Result, completed bool, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(applyDoc{Schema: ApplyResultSchema, Plan: res.Plan, Completed: completed,
			Members: orEmpty(res.Members), Counts: res.Counts})
	}
	ew := &errWriter{w: out}
	w := io.Writer(ew)
	fmt.Fprintf(w, "Apply of plan %s%s\n", res.Plan, map[bool]string{true: "", false: " (stopped early)"}[completed])
	for _, m := range res.Members {
		fmt.Fprintf(w, "  %7d  %-24s %-12s %-18s %s\n", m.PID, trunc(displayPath(m.Name), 24), m.Category, m.Outcome, displayPath(m.Reason))
	}
	fmt.Fprint(w, "Totals:")
	for _, o := range audit.AllOutcomes {
		if n := res.Counts[o]; n > 0 {
			fmt.Fprintf(w, " %s=%d", o, n)
		}
	}
	fmt.Fprintln(w)
	return ew.err
}

// WriteRefusal renders a whole-plan refusal.
func WriteRefusal(out io.Writer, planID, reason string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(applyDoc{Schema: ApplyResultSchema, Plan: displayPath(planID), Members: []execute.MemberResult{},
			Counts: map[string]int{}, Refused: displayPath(reason)})
	}
	_, err := fmt.Fprintf(out, "refused: %s\nNothing was signalled.\n", displayPath(reason))
	return err
}
