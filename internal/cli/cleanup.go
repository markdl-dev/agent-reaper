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
	"github.com/markdl-dev/agent-reaper/internal/execute"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// applyAvailability reports whether this host can apply plans: apply needs
// exit and program-replacement watching (unavailable on Linux, research R9).
func applyAvailability() report.ApplyAvailability {
	if err := execute.ProbeWatch(newWatcher); err != nil {
		return report.ApplyAvailability{Available: false, Reason: err.Error()}
	}
	return report.ApplyAvailability{Available: true}
}

// Replaceable in tests.
var (
	newWatcher                          = execute.NewWatcher
	newProber  func() execute.Prober    = func() execute.Prober { return execute.SystemProber{} }
	newSigner  func() execute.Signaller = func() execute.Signaller { return execute.UnixSignaller{} }
)

func runApply(o *options, id string, stdout, stderr io.Writer) int {
	pol, err := policy.Load(o.policy, o.policySet)
	if err != nil {
		errOut(stderr, err)
		return ExitPolicy
	}
	// Like plan, apply creates the default state directory so that every
	// refusal is recorded (an explicit --state-dir is never created).
	sd, err := openStateDir(o, true)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	home, _ := os.UserHomeDir()
	cfg := execute.Config{State: sd, Ledger: audit.New(sd), Policy: pol, Collector: newCollector(), Home: home,
		UID: os.Getuid(), Now: time.Now, NewWatcher: newWatcher, Prober: newProber(), Signaller: newSigner(), OpenFiles: proc.OpenFiles}
	ctx, cancel := context.WithTimeout(context.Background(), pol.Cleanup.ApplyWindow+pol.Cleanup.Wait+2*time.Minute)
	defer cancel()
	res, err := execute.Run(ctx, cfg, execute.Request{PlanID: id, Digest: o.digest})
	var refusal *execute.Refusal
	var le *plan.LedgerError
	switch {
	case errors.As(err, &refusal):
		if werr := report.WriteRefusal(stdout, id, refusal.Reason, o.json); werr != nil {
			fmt.Fprintf(stderr, "agent-reaper: %v\n", werr)
			return ExitRuntime // the refusal is recorded, but its output was not delivered
		}
		return ExitRefused
	case errors.As(err, &le):
		if res != nil {
			_ = report.WriteApply(stdout, res, false, o.json)
		}
		errOut(stderr, err)
		return ExitLedger
	case err != nil:
		return cleanupExit(stderr, err)
	}
	if err := report.WriteApply(stdout, res, true, o.json); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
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

// newIdentity reads a live identity (replaceable in tests).
var newIdentity = proc.ReadIdentity

func runPlanEscalate(o *options, stdout, stderr io.Writer) int {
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
	c, err := plan.Escalate(sd, l, plan.EscalateRequest{SourceID: o.escalate, Policy: pol, Now: time.Now, User: l.User,
		ToolVersion: Version, Platform: runtime.GOOS, Identity: newIdentity,
		Capability: func() error { return execute.ProbeWatch(newWatcher) }})
	var refused *plan.EscalateRefused
	if errors.As(err, &refused) {
		if werr := report.WriteRefusal(stdout, o.escalate, refused.Reason, o.json); werr != nil {
			fmt.Fprintf(stderr, "agent-reaper: %v\n", werr)
			return ExitRuntime
		}
		return ExitRefused
	}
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

// stateView is a read-only snapshot for plan views that tolerates a
// concurrent writer: a partial ledger tail while the state lock is held is a
// write in progress, not damage.
type stateView struct {
	sd      *state.Dir
	lg      *audit.Log
	damaged bool // integrity problems that are not a write in progress
	held    bool // another command holds the state lock
}

func readerFor(sd *state.Dir) (func() (*audit.Log, error), func() bool) {
	read := func() (*audit.Log, error) {
		lg, err := audit.New(sd).Read()
		if err != nil {
			return nil, &plan.LedgerError{Err: err}
		}
		return lg, nil
	}
	held := func() bool { h, _ := sd.LockHeld(); return h }
	return read, held
}

func loadView(sd *state.Dir) (*stateView, error) {
	read, held := readerFor(sd)
	lg, problems, inProgress, err := auditView(read, held)
	if err != nil {
		return nil, err
	}
	return &stateView{sd: sd, lg: lg, damaged: len(problems) > 0, held: inProgress || held()}, nil
}

// planStatus derives the displayed status and note of a stored plan.
func planStatus(pi *audit.PlanInfo, raw []byte, now time.Time, lockHeld bool) (string, string) {
	switch {
	case pi == nil && lockHeld:
		return "in-progress", "no creation record yet; a plan or apply command holds the state lock"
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

// planRows builds `plan list` rows from one view; missing reports whether a
// plan file lacked its creation record (a writer may have just finished).
func planRows(v *stateView) ([]report.PlanRow, bool, error) {
	var rows []report.PlanRow
	plans := v.lg.Plans()
	seen := map[string]bool{}
	store, err := plan.StoreAt(v.sd)
	if err != nil {
		return nil, false, err
	}
	entries, err := store.List()
	if err != nil {
		return nil, false, err
	}
	missing := false
	now := time.Now()
	for _, e := range entries {
		if e.ID == "" {
			rows = append(rows, report.PlanRow{ID: displayPath(e.Name), Status: "invalid", Note: "not a plan file"})
			continue
		}
		seen[e.ID] = true
		p, raw, err := store.Load(e.ID)
		if err != nil {
			rows = append(rows, report.PlanRow{ID: e.ID, Status: "invalid", Note: displayPath(err.Error())})
			continue
		}
		if plans[e.ID] == nil {
			missing = true
		}
		st, note := planStatus(plans[e.ID], raw, now, v.held)
		rows = append(rows, report.PlanRow{ID: p.ID, Kind: displayPath(p.Kind), Status: st, Created: p.Created, Expires: p.Expires,
			Trees: len(p.Trees), Members: len(p.MemberPIDs()), Note: note})
	}
	for _, id := range v.lg.PlanIDsInOrder() {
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
	return rows, missing, nil
}

func runPlanList(o *options, stdout, stderr io.Writer) int {
	sd, err := openStateDir(o, false)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	var rows []report.PlanRow
	code := ExitOK
	if sd != nil {
		v, err := loadView(sd)
		if err != nil {
			return cleanupExit(stderr, err)
		}
		r, missing, err := planRows(v)
		if err != nil {
			return cleanupExit(stderr, err)
		}
		if missing {
			// Creation publishes the plan file before its ledger record; a
			// writer may have finished since the first read.
			if v2, err := loadView(sd); err == nil {
				if r2, _, err := planRows(v2); err == nil {
					v, r = v2, r2
				}
			}
		}
		rows = r
		if v.damaged {
			fmt.Fprintln(stderr, "agent-reaper: audit ledger is damaged; plan statuses cannot be trusted (see `agent-reaper audit`)")
			code = ExitLedger
		}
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
	sd, err := openStateDir(o, false)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	if sd == nil {
		fmt.Fprintf(stderr, "agent-reaper: plan %s not found\n", id)
		return ExitNotFound
	}
	untrusted := func(status, note string) int {
		// Never render an untrusted plan's contents.
		if err := report.WriteUntrustedPlan(stdout, id, status, note, o.json); err != nil {
			fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
			return ExitRuntime
		}
		return ExitRefused
	}
	store, err := plan.StoreAt(sd)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	p, raw, err := store.Load(id)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(stderr, "agent-reaper: plan %s not found\n", id)
		return ExitNotFound
	}
	if err != nil {
		// The file exists but is unsafe or malformed: refused, not absent.
		return untrusted("invalid", displayPath(err.Error()))
	}
	v, err := loadView(sd)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	if v.lg.Plans()[id] == nil {
		if v2, err := loadView(sd); err == nil {
			v = v2 // the creating command may have finished meanwhile
		}
	}
	if v.damaged {
		// A damaged ledger cannot vouch for any plan: never render contents.
		if code := untrusted("unverified", "the audit ledger is damaged (see `agent-reaper audit`)"); code != ExitRefused {
			return code
		}
		return ExitLedger
	}
	st, note := planStatus(v.lg.Plans()[id], raw, time.Now(), v.held)
	if st == "invalid" || st == "in-progress" {
		return untrusted(st, note)
	}
	if note != "" {
		st += " (" + note + ")"
	}
	if err := report.WritePlanShow(stdout, p, plan.Digest(raw), st, o.json); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
}

// auditView is audit.View with the CLI's retry delay.
func auditView(read func() (*audit.Log, error), held func() bool) (*audit.Log, []audit.Problem, bool, error) {
	return audit.View(read, held, viewRetryDelay)
}

// viewRetryDelay spaces retries of a snapshot taken during a write.
var viewRetryDelay = 100 * time.Millisecond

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
