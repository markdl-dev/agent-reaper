package plan

import (
	"context"
	"fmt"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// LedgerError means the audit ledger is damaged or a record could not be
// stored durably; the command must stop (exit 7).
type LedgerError struct {
	Problems []audit.Problem
	Err      error
}

func (e *LedgerError) Error() string {
	if e.Err != nil {
		return "audit ledger: " + e.Err.Error()
	}
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, fmt.Sprintf("line %d: %s", p.Line, p.Msg))
	}
	return "audit ledger damaged: " + strings.Join(parts, "; ")
}

func (e *LedgerError) Unwrap() error { return e.Err }

// Created is the outcome of Create. Plan is nil when nothing was eligible.
type Created struct {
	Result     *Result
	Plan       *Plan
	Digest     string
	Reconciled int
}

// Create runs the plan-creation flow under the exclusive state lock: verify
// the ledger, reconcile interrupted applies, build, store the plan file
// durably, then durably record its creation (spec FR-022, FR-038, FR-039,
// FR-040). If the creation record cannot be stored no preview is returned, and
// the orphaned plan file can never be applied.
func Create(ctx context.Context, sd *state.Dir, l *audit.Ledger, b *Builder, req Request) (*Created, error) {
	lock, err := sd.Lock()
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	lg, err := l.Read()
	if err != nil {
		return nil, &LedgerError{Err: err}
	}
	if !lg.Intact() {
		return nil, &LedgerError{Problems: problemsOf(lg)}
	}
	store, err := OpenStore(sd)
	if err != nil {
		return nil, err
	}
	recorded := lg.Plans()
	n, err := l.Reconcile(lg, func(id string) ([]int, error) {
		p, raw, err := store.Load(id)
		if err != nil {
			return nil, err
		}
		if pi := recorded[id]; pi == nil || Digest(raw) != pi.Digest {
			// An altered plan file must not define the interrupted members;
			// reconciliation falls back to the recorded intents.
			return nil, fmt.Errorf("plan %s differs from its recorded digest", id)
		}
		return p.MemberPIDs(), nil
	})
	if err != nil {
		return nil, &LedgerError{Err: err}
	}
	res, err := b.Build(ctx, req)
	if err != nil {
		return nil, err
	}
	out := &Created{Result: res, Reconciled: n}
	if res.Plan == nil {
		return out, nil
	}
	_, digest, err := store.Save(res.Plan)
	if err != nil {
		return nil, err
	}
	exp := res.Plan.Expires
	if err := l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: res.Plan.ID, Digest: digest,
		Kind: res.Plan.Kind, Expires: &exp}); err != nil {
		return nil, &LedgerError{Err: err}
	}
	out.Plan, out.Digest = res.Plan, digest
	return out, nil
}

// problemsOf lists a damaged ledger's problems, including a partial tail.
func problemsOf(lg *audit.Log) []audit.Problem {
	ps := append([]audit.Problem{}, lg.Problems...)
	if lg.PartialTail {
		ps = append(ps, audit.Problem{Line: lg.TailLine, Msg: "incomplete record (truncated write)"})
	}
	return ps
}
