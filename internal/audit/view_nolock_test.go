package audit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"testing"
	"time"
)

// Spec 004 T035 (FR-021, FR-046): the dashboard's ledger view never opens or
// probes the state lock. A held lock does not change its result; an
// incomplete final line is "in progress", a complete invalid line damage.
func TestViewWithoutLock(t *testing.T) {
	l, sd := newLedger(t)
	for _, id := range []string{"p1", "p2"} {
		if err := l.Append(mustRead(t, l), created(id)); err != nil {
			t.Fatal(err)
		}
	}
	held, err := sd.Lock() // another command holds the lock throughout
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	lg, problems, inProgress, err := ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(problems) != 0 || inProgress || len(lg.Records) != 2 {
		t.Fatalf("intact ledger: %d records, %v, %v, %v", len(lg.Records), problems, inProgress, err)
	}

	// An append in progress: an incomplete final line.
	f, err := os.OpenFile(l.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"v":1,"seq":3,"ty`); err != nil {
		t.Fatal(err)
	}
	f.Close()
	lg, problems, inProgress, err = ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(problems) != 0 || !inProgress || len(lg.Records) != 2 {
		t.Fatalf("partial tail: %d records, problems %v, in progress %v, %v", len(lg.Records), problems, inProgress, err)
	}

	// A complete invalid line is damage, not progress.
	f, _ = os.OpenFile(l.Path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("pe\":\"x\"}\n")
	f.Close()
	_, problems, _, err = ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(problems) == 0 {
		t.Fatalf("damaged line not reported: %v %v", problems, err)
	}
}

// Review B pass 1: an anchor problem that persists with no partial tail is
// damage (as `audit` reports it), not an append in progress.
func TestViewWithoutLockPersistentAnchorDamage(t *testing.T) {
	l, sd := newLedger(t)
	for _, id := range []string{"p1", "p2"} { // a missing anchor is damage from two records on
		if err := l.Append(mustRead(t, l), created(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(sd.Path + "/" + HeadName); err != nil {
		t.Fatal(err)
	}
	_, problems, inProgress, err := ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(problems) == 0 || inProgress {
		t.Fatalf("missing anchor: problems %v, in progress %v, %v", problems, inProgress, err)
	}
}

// Review B pass 4: transient anchor problems while the ledger keeps growing
// (a writer appending several records) are an append in progress; the same
// problems on an unchanged ledger are damage.
func TestViewWithoutLockActiveWriter(t *testing.T) {
	transient := []Problem{{Line: 5, Msg: "ledger anchor is stale", Transient: true}}
	var size int64
	growing := func() (*Log, error) {
		size += 100
		return &Log{Problems: transient, size: size}, nil
	}
	_, problems, inProgress, err := ViewWithoutLock(growing, time.Millisecond)
	if err != nil || len(problems) != 0 || !inProgress {
		t.Fatalf("growing ledger: problems %v, in progress %v, %v", problems, inProgress, err)
	}
	// Growth between the first two reads, anchor still pending on the third.
	sizes := []int64{100, 200, 200}
	i := 0
	earlyGrowth := func() (*Log, error) { lg := &Log{Problems: transient, size: sizes[i]}; i++; return lg, nil }
	if _, problems, inProgress, _ := ViewWithoutLock(earlyGrowth, time.Millisecond); len(problems) != 0 || !inProgress {
		t.Fatalf("growth then pause: problems %v, in progress %v", problems, inProgress)
	}
	// A shrinking (truncated) ledger is damage, never an active writer.
	size = 1000
	shrinking := func() (*Log, error) { size -= 100; return &Log{Problems: transient, size: size}, nil }
	if _, problems, inProgress, _ := ViewWithoutLock(shrinking, time.Millisecond); len(problems) == 0 || inProgress {
		t.Fatalf("shrinking ledger: problems %v, in progress %v", problems, inProgress)
	}
	// Any decrease between reads proves records were removed: damage, even
	// when the last read is intact or the ledger grew before (review B pass 7).
	for name, seq := range map[string][]*Log{
		"up-up-down":  {{Problems: transient, size: 100}, {Problems: transient, size: 200}, {Problems: transient, size: 150}},
		"down-intact": {{Problems: transient, size: 200}, {size: 100}},
	} {
		j := 0
		read := func() (*Log, error) { lg := seq[j]; j++; return lg, nil }
		if _, problems, inProgress, _ := ViewWithoutLock(read, time.Millisecond); len(problems) == 0 || inProgress {
			t.Errorf("%s: problems %v, in progress %v", name, problems, inProgress)
		}
	}
	// A smaller read that also ends in an incomplete line keeps the in-progress
	// flag next to the damage (review B pass 10).
	k := 0
	partial := []*Log{{Problems: transient, size: 300}, {PartialTail: true, size: 200}}
	if _, problems, inProgress, _ := ViewWithoutLock(func() (*Log, error) { lg := partial[k]; k++; return lg, nil }, time.Millisecond); len(problems) == 0 || !inProgress {
		t.Errorf("shrink with partial tail: problems %v, in progress %v", problems, inProgress)
	}
	stable := func() (*Log, error) { return &Log{Problems: transient, size: 500}, nil }
	_, problems, inProgress, err = ViewWithoutLock(stable, time.Millisecond)
	if err != nil || len(problems) == 0 || inProgress {
		t.Fatalf("unchanged ledger: problems %v, in progress %v, %v", problems, inProgress, err)
	}
}

// The view takes no lock probe at all: its signature has none, and its body
// calls nothing named LockHeld or Lock.
func TestViewWithoutLockHasNoLockSeam(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "view.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "ViewWithoutLock" {
			continue
		}
		found = true
		if fn.Type.Params.NumFields() != 2 {
			t.Errorf("ViewWithoutLock takes %d parameters; want read and delay only", fn.Type.Params.NumFields())
		}
		ast.Inspect(fn, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "LockHeld" || sel.Sel.Name == "Lock" || sel.Sel.Name == "Flock") {
				t.Errorf("ViewWithoutLock references %s", sel.Sel.Name)
			}
			return true
		})
	}
	if !found {
		t.Fatal("ViewWithoutLock not found in view.go")
	}
}
