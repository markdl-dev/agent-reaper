package execute

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// Prober reads live process identities immediately before an action.
type Prober interface {
	Identity(pid int) (*proc.LiveIdentity, error) // proc.ErrGone when absent
	Table() (map[int]proc.LiveIdentity, error)
}

// SystemProber reads the real process table.
type SystemProber struct{}

// Identity implements Prober.
func (SystemProber) Identity(pid int) (*proc.LiveIdentity, error) { return proc.ReadIdentity(pid) }

// Table implements Prober.
func (SystemProber) Table() (map[int]proc.LiveIdentity, error) { return proc.ReadTableLite() }

// Engine applies one authorized plan. Every field is required except Trace.
type Engine struct {
	Ledger    *audit.Ledger
	Log       *audit.Log
	Collector proc.Collector
	Policy    *policy.Policy
	Home      string
	Prober    Prober
	Watcher   Watcher
	Signaller Signaller
	OpenFiles func(ctx context.Context, pids []int) map[int]int
	Now       func() time.Time
	// Trace, when set, receives each safety-relevant step in order (tests).
	Trace func(step string)
}

// MemberResult is one member's outcome.
type MemberResult struct {
	PID      int    `json:"pid"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Outcome  string `json:"outcome"`
	Reason   string `json:"reason"`
}

// Result is the outcome of a completed apply.
type Result struct {
	Plan    string         `json:"plan"`
	Members []MemberResult `json:"members"`
	Counts  map[string]int `json:"counts"`
}

func (e *Engine) trace(format string, a ...any) {
	if e.Trace != nil {
		e.Trace(fmt.Sprintf(format, a...))
	}
}

// run holds the state of one apply.
type run struct {
	e         *Engine
	p         *plan.Plan
	res       *Result
	recorded  map[int]bool
	signalled map[int]plan.Member // awaiting the shared wait
	exited    map[int]bool        // exit seen for a signalled member
	replaced  map[int]bool        // exec seen for a signalled member
	// Events retained for every watched process for the whole apply, so no
	// safety-relevant event is lost between per-member drains.
	exitSeen map[int]bool // exit of a not-yet-signalled process
	execSeen map[int]bool // exec of a not-yet-signalled process
	forkSeen map[int]bool // fork by any watched process (signalled or not)
}

// drain retains watcher events: exits and execs of signalled members feed
// the wait; every other exit, exec and fork is remembered per pid.
func (r *run) drain(evs []Event) {
	for _, ev := range evs {
		_, signalled := r.signalled[ev.PID]
		switch {
		case ev.Kind == EventFork:
			r.forkSeen[ev.PID] = true
		case signalled && ev.Kind == EventExit:
			r.exited[ev.PID] = true
		case signalled && ev.Kind == EventExec:
			r.replaced[ev.PID] = true
		case ev.Kind == EventExit:
			r.exitSeen[ev.PID] = true
		case ev.Kind == EventExec:
			r.execSeen[ev.PID] = true
		}
	}
}

// treeForked reports a fork by any member of t (FR-028).
func (r *run) treeForked(t plan.Tree) (int, bool) {
	for _, m := range t.Members {
		if r.forkSeen[m.Identity.PID] {
			return m.Identity.PID, true
		}
	}
	return 0, false
}

func auditMember(m plan.Member) *audit.Member {
	return &audit.Member{PID: m.Identity.PID, Start: m.Identity.Start, UID: m.Identity.UID, Exe: m.Identity.Exe,
		Comm: m.Identity.Comm, Category: string(m.Category)}
}

// outcome durably records exactly one outcome for a member.
func (r *run) outcome(m plan.Member, o, reason string) error {
	pid := m.Identity.PID
	if r.recorded[pid] {
		return nil
	}
	reason = display.Path(reason)
	if err := r.e.Ledger.Append(r.e.Log, audit.Record{Type: audit.TypeOutcome, Plan: r.p.ID, Member: auditMember(m), Outcome: o, Reason: reason}); err != nil {
		return &plan.LedgerError{Err: err}
	}
	r.recorded[pid] = true
	r.res.Members = append(r.res.Members, MemberResult{PID: pid, Name: display.Name(m.Identity.Exe), Category: string(m.Category), Outcome: o, Reason: reason})
	r.res.Counts[o]++
	return nil
}

// Apply runs the plan (spec FR-024…FR-032). It returns a *plan.LedgerError if
// a record cannot be stored durably; no signal is sent after such a failure.
func (e *Engine) Apply(ctx context.Context, a *Authorized) (*Result, error) {
	p := a.Plan
	r := &run{e: e, p: p, res: &Result{Plan: p.ID, Counts: map[string]int{}}, recorded: map[int]bool{},
		signalled: map[int]plan.Member{}, exited: map[int]bool{}, replaced: map[int]bool{},
		exitSeen: map[int]bool{}, execSeen: map[int]bool{}, forkSeen: map[int]bool{}}
	// Consume the plan before any revalidation (FR-006, FR-038).
	if err := e.Ledger.Append(e.Log, audit.Record{Type: audit.TypeApplyStarted, Plan: p.ID}); err != nil {
		return nil, &plan.LedgerError{Err: err}
	}
	e.trace("apply-started")
	var runawayRoots []int
	for _, t := range p.Trees {
		if t.Runaway {
			runawayRoots = append(runawayRoots, t.Root)
		}
	}
	samples, obsErr := e.observe(ctx, runawayRoots)
	for _, t := range p.Trees {
		var err error
		if obsErr != nil {
			err = r.abandon(t, -1, "", "", "apply-time re-observation failed: "+obsErr.Error())
		} else {
			err = r.applyTree(t, samples)
		}
		if err != nil {
			return r.res, err
		}
	}
	if err := r.wait(time.Duration(p.Wait)); err != nil {
		return r.res, err
	}
	if err := e.Ledger.Append(e.Log, audit.Record{Type: audit.TypeApplyEnded, Plan: p.ID, Counts: r.res.Counts}); err != nil {
		return r.res, &plan.LedgerError{Err: err}
	}
	e.trace("apply-ended")
	return r.res, nil
}

// observe takes the apply-time samples (FR-026); open files are counted per
// sample for runaway roots only.
func (e *Engine) observe(ctx context.Context, runawayRoots []int) ([]sample, error) {
	c := e.Policy.Cleanup
	out := make([]sample, 0, c.ApplySamples)
	for i := 0; i < c.ApplySamples; i++ {
		snap, err := e.Collector.Collect(ctx, proc.Options{SampleWindow: c.ApplySampleWindow(), Home: e.Home})
		if err != nil {
			return nil, err
		}
		s := sample{snap: snap, normal: classify.ClassifyWith(snap, e.Policy, classify.Options{}),
			ignore: classify.ClassifyWith(snap, e.Policy, classify.Options{IgnoreActivity: true}), files: map[int]int{}}
		if len(runawayRoots) > 0 && e.OpenFiles != nil {
			s.files = e.OpenFiles(ctx, runawayRoots)
		}
		out = append(out, s)
	}
	return out, nil
}

// abandon records the failing member (index fail, if any) with its outcome
// and every other unrecorded, unsignalled member of the tree as skipped (or
// raced), so no further member of an abandoned tree is signalled (FR-024,
// FR-028). Members already signalled keep their pending wait outcome.
func (r *run) abandon(t plan.Tree, fail int, failOutcome, failReason, why string) error {
	if fail >= 0 {
		if err := r.outcome(t.Members[fail], failOutcome, failReason); err != nil {
			return err
		}
	}
	for i, m := range t.Members {
		if _, signalled := r.signalled[m.Identity.PID]; i == fail || signalled || r.recorded[m.Identity.PID] {
			continue
		}
		o := audit.OutcomeSkipped
		if failOutcome == audit.OutcomeRaced {
			o = audit.OutcomeRaced
		}
		if err := r.outcome(m, o, "tree abandoned: "+why); err != nil {
			return err
		}
	}
	return nil
}

// precheck verifies one member across all apply samples: "" when eligible,
// otherwise an outcome and reason. gone reports members already exited.
func (r *run) precheck(t plan.Tree, m plan.Member, samples []sample, members map[int]bool, gone map[int]bool) (string, string) {
	pid := m.Identity.PID
	last := samples[len(samples)-1]
	for i, s := range samples {
		if s.snap.Changed[pid] {
			// The collector dropped it because its identity changed during
			// the sample (for example an exec): a replacement, not an exit.
			return audit.OutcomeIdentityMismatch, fmt.Sprintf("identity changed during apply sample %d of %d", i+1, len(samples))
		}
	}
	lp := last.snap.Processes[pid]
	if lp == nil || lp.State == proc.StateZombie {
		return audit.OutcomeGone, "exited before apply"
	}
	for i, s := range samples {
		sp := s.snap.Processes[pid]
		if sp == nil {
			// Every sample must show the member (fail closed): an unobserved
			// interval cannot be re-qualified.
			return audit.OutcomeSkipped, fmt.Sprintf("not observed in apply sample %d of %d", i+1, len(samples))
		}
		if ok, why := sameIdentity(m.Identity, sp.PID, sp.UID, sp.PGID, sp.StartTime, sp.Executable, sp.Comm); !ok {
			return audit.OutcomeIdentityMismatch, fmt.Sprintf("%s (apply sample %d)", why, i+1)
		}
		if !r.ancestryOK(m, sp.PPID, members, gone, s) {
			return audit.OutcomeRaced, fmt.Sprintf("parent changed from %d to %d (apply sample %d)", m.Identity.PPID, sp.PPID, i+1)
		}
		if why := requalify(r.e.Policy, t, m, s, r.p.Kind == plan.KindEscalation); why != "" {
			return audit.OutcomeSkipped, why
		}
	}
	if t.Runaway && pid == t.Root && r.p.Kind != plan.KindEscalation {
		if ok, why := runawaySustained(r.e.Policy, samples, pid); !ok {
			return audit.OutcomeSkipped, why
		}
	}
	return "", ""
}

// ancestryOK accepts the planned parent, or reparenting to init caused by a
// planned parent's exit (FR-025, FR-028).
func (r *run) ancestryOK(m plan.Member, ppid int, members, gone map[int]bool, s sample) bool {
	if ppid == m.Identity.PPID {
		return true
	}
	parent := m.Identity.PPID
	parentGone := gone[parent] || (s.snap != nil && s.snap.Processes[parent] == nil)
	return ppid == 1 && members[parent] && parentGone
}

// signal is SIGTERM for cleanup plans and SIGKILL only for an authorized
// escalation plan (FR-029, FR-034).
func (r *run) signal() syscall.Signal {
	if r.p.Kind == plan.KindEscalation && r.p.Action == plan.ActionForcedStop {
		return syscall.SIGKILL
	}
	return syscall.SIGTERM
}

func (r *run) signalName() string {
	if r.signal() == syscall.SIGKILL {
		return audit.SignalKill
	}
	return audit.SignalTerm
}

// finalAncestryOK is ancestryOK at signal time: reparenting to init is also
// expected when the planned parent was signalled and has exited since.
func (r *run) finalAncestryOK(m plan.Member, ppid int, members, gone map[int]bool) bool {
	if ppid == m.Identity.PPID {
		return true
	}
	parent := m.Identity.PPID
	if ppid != 1 || !members[parent] {
		return false
	}
	if gone[parent] || r.exited[parent] || r.exitSeen[parent] {
		return true
	}
	if _, signalled := r.signalled[parent]; signalled {
		live, err := r.e.Prober.Identity(parent)
		return errors.Is(err, proc.ErrGone) || (err == nil && live.State == proc.StateZombie)
	}
	return false
}

func (r *run) applyTree(t plan.Tree, samples []sample) error {
	e := r.e
	members := map[int]bool{}
	for _, m := range t.Members {
		members[m.Identity.PID] = true
	}
	gone := map[int]bool{}
	// 1. Whole-tree pre-check: no member is signalled unless all re-qualify.
	for i, m := range t.Members {
		o, why := r.precheck(t, m, samples, members, gone)
		switch o {
		case "":
		case audit.OutcomeGone:
			gone[m.Identity.PID] = true
		default:
			return r.abandon(t, i, o, why, fmt.Sprintf("member %d %s", m.Identity.PID, o))
		}
	}
	// No new members may have joined in any sample (FR-028).
	for _, s := range samples {
		for pid, p := range s.snap.Processes {
			if members[p.PPID] && !members[pid] {
				return r.abandon(t, -1, audit.OutcomeRaced, "", fmt.Sprintf("new process %d joined the tree", pid))
			}
		}
	}
	// 2. Watch every remaining member before the final checks (FR-027).
	for i, m := range t.Members {
		pid := m.Identity.PID
		if gone[pid] {
			continue
		}
		if err := e.Watcher.Add(pid); err != nil {
			if errors.Is(err, ErrGone) {
				gone[pid] = true
				continue
			}
			return r.abandon(t, i, audit.OutcomeError, "cannot watch process: "+err.Error(), "watch failed")
		}
		e.trace("watch %d", pid)
	}
	// 3. Table re-check for new members after the watches exist.
	table, err := e.Prober.Table()
	if err != nil {
		return r.abandon(t, -1, audit.OutcomeSkipped, "", "process table unreadable: "+err.Error())
	}
	for pid, p := range table {
		if members[p.PPID] && !members[pid] && !gone[p.PPID] {
			return r.abandon(t, -1, audit.OutcomeRaced, "", fmt.Sprintf("new process %d joined the tree", pid))
		}
	}
	// 4. Per member: durable intent → final identity → pending events → signal.
	for i, m := range t.Members {
		pid := m.Identity.PID
		if gone[pid] {
			if err := r.outcome(m, audit.OutcomeGone, "exited before its signal"); err != nil {
				return err
			}
			continue
		}
		if err := e.Ledger.Append(e.Log, audit.Record{Type: audit.TypeIntent, Plan: r.p.ID, Member: auditMember(m), Signal: r.signalName()}); err != nil {
			return &plan.LedgerError{Err: err}
		}
		e.trace("intent %d", pid)
		live, err := e.Prober.Identity(pid)
		e.trace("final-identity %d", pid)
		evs, perr := e.Watcher.Pending()
		e.trace("events %d", pid)
		if perr != nil {
			return r.abandon(t, i, audit.OutcomeError, "watch failed: "+perr.Error(), "watch failed")
		}
		r.drain(evs)
		switch {
		case r.exitSeen[pid] || errors.Is(err, proc.ErrGone) || (err == nil && live.State == proc.StateZombie):
			// Exit wins over a read error caused by the exit itself.
			gone[pid] = true
			if err := r.outcome(m, audit.OutcomeGone, "exited before its signal"); err != nil {
				return err
			}
			continue
		case r.execSeen[pid]:
			return r.abandon(t, i, audit.OutcomeIdentityMismatch, "program replaced before its signal", fmt.Sprintf("member %d replaced its program", pid))
		case err != nil:
			return r.abandon(t, i, audit.OutcomeIdentityMismatch, "identity could not be re-read: "+err.Error(), "identity unverifiable")
		}
		if ok, why := sameIdentity(m.Identity, live.PID, live.UID, live.PGID, live.StartTime, live.Exe, live.Comm); !ok {
			return r.abandon(t, i, audit.OutcomeIdentityMismatch, why, fmt.Sprintf("member %d identity changed", pid))
		}
		if !r.finalAncestryOK(m, live.PPID, members, gone) {
			return r.abandon(t, i, audit.OutcomeRaced, fmt.Sprintf("parent changed from %d to %d", m.Identity.PPID, live.PPID), "ancestry changed")
		}
		if forker, forked := r.treeForked(t); forked {
			return r.abandon(t, i, audit.OutcomeRaced, fmt.Sprintf("tree member %d started a new process", forker), "new process in the tree")
		}
		err = e.Signaller.Signal(pid, r.signal())
		e.trace("signal %d", pid)
		switch {
		case err == nil:
			r.signalled[pid] = m
		case errors.Is(err, unix.EPERM):
			if err := r.outcome(m, audit.OutcomeDenied, "permission denied"); err != nil {
				return err
			}
		case errors.Is(err, unix.ESRCH):
			gone[pid] = true // lets reparented children pass the ancestry check
			if err := r.outcome(m, audit.OutcomeGone, "exited before its signal"); err != nil {
				return err
			}
		default:
			if err := r.outcome(m, audit.OutcomeError, err.Error()); err != nil {
				return err
			}
		}
	}
	return nil
}

// wait observes every signalled member for up to the shared bound (FR-030).
func (r *run) wait(bound time.Duration) error {
	e := r.e
	deadline := e.Now().Add(bound)
	pending := func() int {
		n := 0
		for pid := range r.signalled {
			if !r.exited[pid] && !r.replaced[pid] {
				n++
			}
		}
		return n
	}
	watchLost := ""
	for pending() > 0 {
		left := deadline.Sub(e.Now())
		if left <= 0 {
			break
		}
		evs, err := e.Watcher.Wait(left)
		if err != nil {
			watchLost = err.Error() // probes cannot exclude a same-image exec: fail closed below
			break
		}
		r.drain(evs)
	}
	for _, t := range r.p.Trees {
		for _, m := range t.Members {
			pid := m.Identity.PID
			if _, ok := r.signalled[pid]; !ok || r.recorded[pid] {
				continue
			}
			o, why := audit.OutcomeDone, "exited after the graceful stop request"
			if r.signal() == syscall.SIGKILL {
				why = "exited after forced termination"
			}
			switch {
			case r.replaced[pid]:
				o, why = audit.OutcomeRaced, "program replaced after the stop request"
			case r.forkSeen[pid]:
				// A new process joined the tree after the stop request; it was
				// not signalled (FR-028), so the tree is not cleanly stopped.
				o, why = audit.OutcomeRaced, "started a new process after the stop request; the new process was not signalled"
			case r.exited[pid]:
			default:
				live, err := e.Prober.Identity(pid)
				switch {
				case errors.Is(err, proc.ErrGone) || (err == nil && live.State == proc.StateZombie):
				case err != nil:
					o, why = audit.OutcomeRaced, "identity could not be re-read after the wait: "+err.Error()
				case watchLost != "":
					o, why = audit.OutcomeRaced, "still running, but exit/exec watching was lost during the wait ("+watchLost+"); program replacement cannot be excluded"
				default:
					if ok, _ := sameIdentity(m.Identity, live.PID, live.UID, live.PGID, live.StartTime, live.Exe, live.Comm); ok {
						o, why = audit.OutcomeSurvived, fmt.Sprintf("still running after %s; no forced termination", bound)
						if r.signal() == syscall.SIGKILL {
							why = fmt.Sprintf("still running %s after forced termination (likely in an uninterruptible state)", bound)
						}
					} else {
						o, why = audit.OutcomeRaced, "identity changed during the wait"
					}
				}
			}
			if err := r.outcome(m, o, why); err != nil {
				return err
			}
		}
	}
	return nil
}
