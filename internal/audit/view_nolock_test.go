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

	v, err := ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(v.Problems) != 0 || v.InProgress || v.Unconfirmed || len(v.Log.Records) != 2 {
		t.Fatalf("intact ledger: %+v, %v", v, err)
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
	v, err = ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(v.Problems) != 0 || !v.InProgress || v.Unconfirmed || len(v.Log.Records) != 2 {
		t.Fatalf("partial tail: %+v, %v", v, err)
	}

	// A complete invalid line is damage, not progress.
	f, _ = os.OpenFile(l.Path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("pe\":\"x\"}\n")
	f.Close()
	v, err = ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(v.Problems) == 0 || v.Unconfirmed {
		t.Fatalf("damaged line not reported as confirmed damage: %+v %v", v, err)
	}
}

// Review B pass 1 and pass 12 (DR-022): an anchor problem that persists with
// no partial tail is never hidden and never called an append in progress.
// Without the state lock the dashboard cannot tell it from a stalled writer,
// so it is shown as unconfirmed with every problem listed.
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
	v, err := ViewWithoutLock(l.Read, time.Millisecond)
	if err != nil || len(v.Problems) == 0 || v.InProgress || !v.Unconfirmed {
		t.Fatalf("missing anchor: %+v, %v", v, err)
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
	v, err := ViewWithoutLock(growing, time.Millisecond)
	if err != nil || len(v.Problems) != 0 || !v.InProgress || v.Unconfirmed {
		t.Fatalf("growing ledger: %+v, %v", v, err)
	}
	// Growth between the first two reads, anchor still pending on the third.
	sizes := []int64{100, 200, 200}
	i := 0
	earlyGrowth := func() (*Log, error) { lg := &Log{Problems: transient, size: sizes[i]}; i++; return lg, nil }
	if v, _ := ViewWithoutLock(earlyGrowth, time.Millisecond); len(v.Problems) != 0 || !v.InProgress || v.Unconfirmed {
		t.Fatalf("growth then pause: %+v", v)
	}
	// A shrinking (truncated) ledger is damage, never an active writer.
	size = 1000
	shrinking := func() (*Log, error) { size -= 100; return &Log{Problems: transient, size: size}, nil }
	if v, _ := ViewWithoutLock(shrinking, time.Millisecond); len(v.Problems) == 0 || v.InProgress || v.Unconfirmed {
		t.Fatalf("shrinking ledger: %+v", v)
	}
	// Any decrease between reads proves records were removed: damage, even
	// when the last read is intact or the ledger grew before (review B pass 7).
	for name, seq := range map[string][]*Log{
		"up-up-down":  {{Problems: transient, size: 100}, {Problems: transient, size: 200}, {Problems: transient, size: 150}},
		"down-intact": {{Problems: transient, size: 200}, {size: 100}},
	} {
		j := 0
		read := func() (*Log, error) { lg := seq[j]; j++; return lg, nil }
		if v, _ := ViewWithoutLock(read, time.Millisecond); len(v.Problems) == 0 || v.InProgress || v.Unconfirmed {
			t.Errorf("%s: %+v", name, v)
		}
	}
	// A smaller read that also ends in an incomplete line keeps the in-progress
	// flag next to the damage (review B pass 10).
	k := 0
	partial := []*Log{{Problems: transient, size: 300}, {PartialTail: true, size: 200}}
	if v, _ := ViewWithoutLock(func() (*Log, error) { lg := partial[k]; k++; return lg, nil }, time.Millisecond); len(v.Problems) == 0 || !v.InProgress || v.Unconfirmed {
		t.Errorf("shrink with partial tail: %+v", v)
	}
}

// Review B pass 12 (DR-022): transient anchor problems on an unchanged ledger
// may be damage or a writer stalled before its anchor update; without the
// lock the dashboard cannot tell. The state is unconfirmed: every problem is
// returned (never hidden), it is not claimed as an append in progress, and
// it is not claimed as confirmed damage. Any non-transient problem next to
// it is confirmed damage.
func TestViewWithoutLockStableTransientUnconfirmed(t *testing.T) {
	transient := []Problem{
		{Line: 5, Msg: "ledger anchor is stale (2 of 5 records); the anchor was rolled back", Transient: true},
		{Line: 5, Msg: "second transient detail", Transient: true},
	}
	reads := 0
	stable := func() (*Log, error) { reads++; return &Log{Problems: transient, size: 500}, nil }
	v, err := ViewWithoutLock(stable, time.Millisecond)
	if err != nil || !v.Unconfirmed || v.InProgress || len(v.Problems) != len(transient) {
		t.Fatalf("stable transient: %+v, %v", v, err)
	}
	for i, p := range transient {
		if v.Problems[i] != p {
			t.Errorf("problem %d = %+v; want %+v", i, v.Problems[i], p)
		}
	}
	if reads < 2 {
		t.Errorf("stable transient classified after %d read(s); want re-reads first", reads)
	}
	// A stable transient state with an incomplete final line keeps both flags.
	withTail := func() (*Log, error) { return &Log{Problems: transient, PartialTail: true, size: 500}, nil }
	if v, _ := ViewWithoutLock(withTail, time.Millisecond); !v.Unconfirmed || !v.InProgress || len(v.Problems) != len(transient) {
		t.Errorf("stable transient with partial tail: %+v", v)
	}
	mixed := append([]Problem{{Line: 2, Msg: "ledger record differs from its anchor (record edited)"}}, transient...)
	confirmed := func() (*Log, error) { return &Log{Problems: mixed, size: 500}, nil }
	if v, _ := ViewWithoutLock(confirmed, time.Millisecond); v.Unconfirmed || v.InProgress || len(v.Problems) != len(mixed) {
		t.Errorf("non-transient problem: %+v", v)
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
