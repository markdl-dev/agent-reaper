package audit

import "time"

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
