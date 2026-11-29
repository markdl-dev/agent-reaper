package execute

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Config wires a real or test apply.
type Config struct {
	State      *state.Dir
	Ledger     *audit.Ledger
	Policy     *policy.Policy
	Collector  proc.Collector
	Home       string
	UID        int
	Now        func() time.Time
	NewWatcher func() (Watcher, error)
	Prober     Prober
	Signaller  Signaller
	OpenFiles  func(ctx context.Context, pids []int) map[int]int
	Trace      func(string)
}

// Refusal is a whole-plan refusal; it has been recorded in the ledger.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return "refused: " + r.Reason }

// planRef is the plan identifier written on a refusal record: the requested
// id, redacted when it is not a valid plan id (spec FR-021, FR-043).
func planRef(id string) string {
	if plan.ValidID(id) {
		return id
	}
	if id == "" {
		return "(none)"
	}
	return "invalid-id:" + display.Path(id)
}

// ProbeWatch registers a watch on our own pid with a throwaway watcher; it
// fails when exit/exec watching is unavailable or not permitted.
func ProbeWatch(newWatcher func() (Watcher, error)) error {
	pw, err := newWatcher()
	if err != nil {
		return err
	}
	defer pw.Close()
	if err := pw.Add(os.Getpid()); err != nil {
		return fmt.Errorf("process watching is not permitted here: %w", err)
	}
	return nil
}

// Run applies a plan under the exclusive state lock: verify the ledger,
// reconcile interrupted applies, authorize (recording any refusal durably),
// then execute. It returns *Refusal, *plan.LedgerError or state.ErrBusy for
// the respective exit codes.
func Run(ctx context.Context, cfg Config, req Request) (*Result, error) {
	lock, err := cfg.State.Lock()
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	lg, err := cfg.Ledger.Read()
	if err != nil {
		return nil, &plan.LedgerError{Err: err}
	}
	if !lg.Intact() {
		return nil, &plan.LedgerError{Problems: plan.ProblemsOf(lg)}
	}
	store, err := plan.OpenStore(cfg.State)
	if err != nil {
		return nil, err
	}
	if _, err := cfg.Ledger.Reconcile(lg, plan.MembersFunc(lg, store)); err != nil {
		return nil, &plan.LedgerError{Err: err}
	}
	w, werr := cfg.NewWatcher()
	if w != nil {
		defer w.Close()
	}
	if werr == nil {
		// Probe a real registration (on a separate watcher, our own pid)
		// before authorization can consume the plan.
		werr = ProbeWatch(cfg.NewWatcher)
	}
	a, reason := Authorize(lg, store, req, Env{Now: cfg.Now(), UID: cfg.UID, Policy: cfg.Policy, WatchErr: werr})
	if reason != "" {
		reason = display.Path(reason)
		if err := cfg.Ledger.Append(lg, audit.Record{Type: audit.TypePlanRefused, Plan: planRef(req.PlanID), Reason: reason}); err != nil {
			return nil, &plan.LedgerError{Err: err}
		}
		return nil, &Refusal{Reason: reason}
	}
	e := &Engine{Ledger: cfg.Ledger, Log: lg, Collector: cfg.Collector, Policy: cfg.Policy, Home: cfg.Home,
		Prober: cfg.Prober, Watcher: w, Signaller: cfg.Signaller, OpenFiles: cfg.OpenFiles, Now: cfg.Now, Trace: cfg.Trace}
	return e.Apply(ctx, a)
}
