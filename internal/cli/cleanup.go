package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// applyAvailability reports whether this build can apply plans. Increment A
// ships previews only: there is no apply command and no signalling code.
func applyAvailability() report.ApplyAvailability {
	return report.ApplyAvailability{Available: false, Reason: "this build creates previews only; apply arrives in a later release"}
}

// openStateDir resolves and validates the state directory. Read-only callers
// pass create=false and get (nil, nil) when the default directory does not
// exist yet; an explicit --state-dir is never created.
func openStateDir(o *options, create bool) (*state.Dir, error) {
	if o.stateDir != "" {
		return state.Open(o.stateDir, false)
	}
	p, err := paths.System().StateDir()
	if err != nil {
		return nil, &state.Error{Msg: err.Error()}
	}
	if !create {
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
	}
	return state.Open(p, create)
}

// cleanupExit maps cleanup errors to exit codes (contracts/cli.md).
func cleanupExit(stderr io.Writer, err error) int {
	errOut(stderr, err)
	var le *plan.LedgerError
	var se *state.Error
	switch {
	case errors.Is(err, state.ErrBusy):
		return ExitBusy
	case errors.As(err, &le):
		return ExitLedger
	case errors.As(err, &se):
		return ExitRefused
	}
	return ExitRuntime
}

func runPlanCreate(o *options, stdout, stderr io.Writer) int {
	pol, err := policy.Load(o.policy, o.policySet)
	if err != nil {
		errOut(stderr, err)
		return ExitPolicy
	}
	sd, err := openStateDir(o, true)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	l := audit.New(sd)
	home, _ := os.UserHomeDir()
	b := &plan.Builder{Collector: newCollector(), Policy: pol, Home: home, Now: time.Now, OpenFiles: proc.OpenFiles,
		User: l.User, ToolVersion: Version, Platform: runtime.GOOS}
	ctx, cancel := context.WithTimeout(context.Background(), pol.Cleanup.StabilityWindow+2*time.Minute)
	defer cancel()
	c, err := plan.Create(ctx, sd, l, b, plan.Request{Only: o.only, Runaway: o.runaway})
	if err != nil {
		return cleanupExit(stderr, err)
	}
	av := applyAvailability()
	if o.json {
		err = report.WritePlanJSON(stdout, c, pol, av)
	} else {
		err = report.WritePlanPreview(stdout, c, pol, av)
	}
	if err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
}

// readOnlyLedger reads the ledger of an existing state directory without
// writing anything. A missing state directory yields an empty log.
func readOnlyLedger(o *options) (*state.Dir, *audit.Log, error) {
	sd, err := openStateDir(o, false)
	if err != nil || sd == nil {
		return sd, &audit.Log{}, err
	}
	lg, err := audit.New(sd).Read()
	if err != nil {
		return sd, nil, &plan.LedgerError{Err: err}
	}
	return sd, lg, nil
}

// planStatus derives the displayed status and note of a stored plan.
func planStatus(pi *audit.PlanInfo, raw []byte, now time.Time, lockHeld bool) (string, string) {
	switch {
	case pi == nil:
		return "invalid", "no creation record in the audit ledger; can never be applied"
	case plan.Digest(raw) != pi.Digest:
		return "invalid", "file differs from its recorded digest; can never be applied"
	}
	st := pi.Status(now)
	if st == audit.StatusInterrupted && pi.NeedsReconcile() && lockHeld {
		return string(st), "an apply may be in progress (state lock held)"
	}
	return string(st), ""
}

func runPlanList(o *options, stdout, stderr io.Writer) int {
	sd, lg, err := readOnlyLedger(o)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	code := ExitOK
	if !lg.Intact() {
		fmt.Fprintln(stderr, "agent-reaper: audit ledger is damaged; plan statuses cannot be trusted (see `agent-reaper audit`)")
		code = ExitLedger
	}
	var rows []report.PlanRow
	if sd != nil {
		held, _ := sd.LockHeld()
		plans := lg.Plans()
		seen := map[string]bool{}
		entries, err := plan.StoreAt(sd).List()
		if err != nil {
			return cleanupExit(stderr, err)
		}
		now := time.Now()
		for _, e := range entries {
			if e.ID == "" {
				rows = append(rows, report.PlanRow{ID: displayPath(e.Name), Status: "invalid", Note: "not a plan file"})
				continue
			}
			seen[e.ID] = true
			p, raw, err := plan.StoreAt(sd).Load(e.ID)
			if err != nil {
				rows = append(rows, report.PlanRow{ID: e.ID, Status: "invalid", Note: displayPath(err.Error())})
				continue
			}
			st, note := planStatus(plans[e.ID], raw, now, held)
			rows = append(rows, report.PlanRow{ID: p.ID, Kind: displayPath(p.Kind), Status: st, Created: p.Created, Expires: p.Expires,
				Trees: len(p.Trees), Members: len(p.MemberPIDs()), Note: note})
		}
		for _, id := range lg.PlanIDsInOrder() {
			if !seen[id] {
				pi := plans[id]
				shown := id
				if !plan.ValidID(id) {
					shown = displayPath(id) // ids from an edited ledger are untrusted
				}
				rows = append(rows, report.PlanRow{ID: shown, Kind: displayPath(pi.Kind), Status: string(pi.Status(now)), Created: pi.Created,
					Expires: pi.Expires, Note: "plan file missing; can never be applied"})
			}
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	}
	if err := report.WritePlanList(stdout, rows, o.json); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return code
}

func runPlanShow(o *options, id string, stdout, stderr io.Writer) int {
	if !plan.ValidID(id) {
		fmt.Fprintf(stderr, "agent-reaper: %s is not a plan id\n", displayPath(id))
		return ExitNotFound
	}
	sd, lg, err := readOnlyLedger(o)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	if sd == nil {
		fmt.Fprintf(stderr, "agent-reaper: plan %s not found\n", id)
		return ExitNotFound
	}
	p, raw, err := plan.StoreAt(sd).Load(id)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "agent-reaper: plan %s not found\n", id)
		return ExitNotFound
	}
	if err != nil {
		errOut(stderr, err)
		return ExitNotFound
	}
	held, _ := sd.LockHeld()
	st, note := planStatus(lg.Plans()[id], raw, time.Now(), held)
	if st == "invalid" {
		// Never render an untrusted (unrecorded or altered) plan's contents.
		if err := report.WriteInvalidPlan(stdout, id, note, o.json); err != nil {
			fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
			return ExitRuntime
		}
		return ExitRefused
	}
	if note != "" {
		st += " (" + note + ")"
	}
	code := ExitOK
	if !lg.Intact() {
		fmt.Fprintln(stderr, "agent-reaper: audit ledger is damaged; the status cannot be trusted (see `agent-reaper audit`)")
		code = ExitLedger
	}
	if err := report.WritePlanShow(stdout, p, plan.Digest(raw), st, o.json); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return code
}

// auditView reads the ledger and classifies a partial last record: while
// another command holds the state lock it is a write in progress; if the lock
// is free the ledger is read once more (the writer may have finished between
// the read and the probe) and only a partial tail that persists is damage.
func auditView(read func() (*audit.Log, error), held func() bool) (*audit.Log, []audit.Problem, bool, error) {
	var lg *audit.Log
	for attempt := 0; attempt < 2; attempt++ {
		var err error
		if lg, err = read(); err != nil {
			return nil, nil, false, err
		}
		if !lg.PartialTail {
			break
		}
		if held() {
			return lg, append([]audit.Problem{}, lg.Problems...), true, nil
		}
	}
	problems := append([]audit.Problem{}, lg.Problems...)
	if lg.PartialTail {
		problems = append(problems, audit.Problem{Line: lg.TailLine, Msg: "incomplete record (truncated write)"})
	}
	return lg, problems, false, nil
}

func runAudit(o *options, stdout, stderr io.Writer) int {
	sd, err := openStateDir(o, false)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	read := func() (*audit.Log, error) {
		if sd == nil {
			return &audit.Log{}, nil
		}
		lg, err := audit.New(sd).Read()
		if err != nil {
			return nil, &plan.LedgerError{Err: err}
		}
		return lg, nil
	}
	held := func() bool {
		if sd == nil {
			return false
		}
		h, _ := sd.LockHeld()
		return h
	}
	lg, problems, inProgress, err := auditView(read, held)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	f := report.AuditFilter{Plan: o.planFilter, Since: o.since, Until: o.until, Outcomes: o.outcomes}
	if err := report.WriteAudit(stdout, lg, f, problems, inProgress, o.json); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	if len(problems) > 0 {
		return ExitLedger
	}
	return ExitOK
}

// displayPath redacts secrets and shortens home paths in user-visible text.
func displayPath(s string) string { return display.Path(s) }
