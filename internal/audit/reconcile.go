package audit

// Reconcile records every started-but-unended apply as interrupted (spec
// FR-040), listing the members without an outcome. membersOf returns a plan's
// member pids; when it fails, members with an intent but no outcome are listed
// instead. The caller must hold the state lock. It returns how many plans were
// reconciled. Interrupted plans are never resumed.
func (l *Ledger) Reconcile(lg *Log, membersOf func(planID string) ([]int, error)) (int, error) {
	plans := lg.Plans()
	n := 0
	for _, id := range lg.PlanIDsInOrder() {
		p := plans[id]
		if !p.NeedsReconcile() {
			continue
		}
		missing := map[int]bool{}
		if pids, err := membersOf(id); err == nil {
			for _, pid := range pids {
				missing[pid] = true
			}
		} else {
			for pid := range p.Intents {
				missing[pid] = true
			}
		}
		for pid := range p.Outcomes {
			delete(missing, pid)
		}
		if err := l.Append(lg, Record{Type: TypeInterrupted, Plan: id, Missing: sortedInts(missing)}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
