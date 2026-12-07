package audit

import (
	"fmt"
	"time"
)

// View reads the ledger tolerating a concurrent writer. While another
// command holds the state lock, an inconsistent snapshot (partial tail, or a
// ledger/anchor mismatch caught mid-append) is retried briefly and then
// reported as in progress rather than damage. With the lock free the ledger
// is read once more (a writer may have finished between the read and the
// probe); only problems that persist are damage.
func View(read func() (*Log, error), held func() bool, delay time.Duration) (*Log, []Problem, bool, error) {
	const attempts = 3
	var lg *Log
	afterFree := false // the current read was taken after the lock was seen free
	for i := 0; i <= attempts; i++ {
		var err error
		if lg, err = read(); err != nil {
			return nil, nil, false, err
		}
		if lg.Intact() {
			return lg, nil, false, nil
		}
		if !lg.OnlyTransient() || afterFree {
			// Permanent damage is never explained by a concurrent append, and a
			// transient state that persists after the writer left is damage.
			break
		}
		if !held() {
			afterFree = true // read once more, now that no writer is active
			continue
		}
		if i < attempts-1 {
			time.Sleep(delay)
			continue
		}
		return lg, nil, true, nil
	}
	problems := append([]Problem{}, lg.Problems...)
	if lg.PartialTail {
		problems = append(problems, Problem{Line: lg.TailLine, Msg: "incomplete record (truncated write)"})
	}
	return lg, problems, false, nil
}

// LockFreeView is the result of ViewWithoutLock.
type LockFreeView struct {
	Log *Log
	// Problems lists every problem found; none is hidden.
	Problems []Problem
	// InProgress: an incomplete final line, or transient anchor problems
	// while the ledger grew between re-reads (an active writer).
	InProgress bool
	// Unconfirmed: the only problems are transient anchor problems that did
	// not change across the re-reads. Without the state lock this cannot be
	// told apart from a writer stalled before its anchor update, so it is
	// neither confirmed damage nor a write in progress; the locked `audit`
	// command gives the definitive answer (DR-022).
	Unconfirmed bool
}

// ViewWithoutLock reads the ledger for the dashboard without opening or
// probing the state lock (spec 004 FR-021, FR-046; research R9): repeated
// page loads must never make a CLI plan or apply fail with "state lock
// busy". A state a concurrent append can produce (an incomplete final line,
// or the ledger ahead of its anchor) is re-read briefly. An incomplete final
// line that persists is shown as possibly in progress. Transient anchor
// problems while the ledger keeps growing between the re-reads mean a writer
// is active (in progress); the same problems on an unchanged ledger are
// unconfirmed, with every problem kept (DR-022). Every other problem is
// damage. The ledger is append-only, so a read smaller than the one before
// proves records were removed (truncation or rollback): always damage.
func ViewWithoutLock(read func() (*Log, error), delay time.Duration) (LockFreeView, error) {
	const attempts = 3
	var lg *Log
	grew := false // the ledger got strictly larger between any two reads
	for i := 0; i < attempts; i++ {
		prev := lg
		var err error
		if lg, err = read(); err != nil {
			return LockFreeView{}, err
		}
		if prev != nil && lg.size < prev.size {
			problems := append([]Problem(nil), lg.Problems...)
			problems = append(problems, Problem{Line: len(lg.Records), Msg: fmt.Sprintf(
				"the ledger got smaller while it was read (%d to %d bytes): records were removed", prev.size, lg.size)})
			return LockFreeView{Log: lg, Problems: problems, InProgress: lg.PartialTail}, nil
		}
		grew = grew || (prev != nil && lg.size > prev.size)
		if lg.Intact() {
			return LockFreeView{Log: lg}, nil
		}
		if !lg.OnlyTransient() {
			break
		}
		if i < attempts-1 {
			time.Sleep(delay)
		}
	}
	if grew && lg.OnlyTransient() {
		return LockFreeView{Log: lg, InProgress: true}, nil // an active writer, not damage
	}
	return LockFreeView{
		Log:         lg,
		Problems:    append([]Problem(nil), lg.Problems...),
		InProgress:  lg.PartialTail,
		Unconfirmed: len(lg.Problems) > 0 && lg.OnlyTransient(),
	}, nil
}
