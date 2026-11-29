package plan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func createEnv(t *testing.T, gen func(int) []*proc.Process, extra string) (*state.Dir, *audit.Ledger, *Builder) {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(d, false)
	if err != nil {
		t.Fatal(err)
	}
	l := audit.New(sd)
	l.Now = func() time.Time { return buildNow }
	return sd, l, newBuilder(pol(t, extra), gen)
}

func orphanGen(int) []*proc.Process { return []*proc.Process{orphanMCP(100)} }

func TestCreateStoresPlanThenRecord(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	c, err := Create(context.Background(), sd, l, b, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Plan == nil || c.Digest == "" {
		t.Fatalf("created = %+v", c)
	}
	store, _ := OpenStore(sd)
	_, raw, err := store.Load(c.Plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	lg, _ := l.Read()
	pi := lg.Plans()[c.Plan.ID]
	if pi == nil || pi.Digest != Digest(raw) || pi.Digest != c.Digest || pi.Kind != KindCleanup || !pi.Expires.Equal(c.Plan.Expires) {
		t.Fatalf("ledger plan = %+v", pi)
	}
	if st := pi.Status(buildNow); st != audit.StatusPending {
		t.Fatalf("status %s", st)
	}
}

func TestCreateNothingEligibleWritesNothing(t *testing.T) {
	sd, l, b := createEnv(t, func(int) []*proc.Process { return nil }, modes("plan", "orphans"))
	c, err := Create(context.Background(), sd, l, b, Request{})
	if err != nil || c.Plan != nil {
		t.Fatalf("c=%+v err=%v", c, err)
	}
	if _, err := os.Lstat(l.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ledger written although nothing was planned")
	}
	entries, _ := os.ReadDir(filepath.Join(sd.Path, "plans"))
	if len(entries) != 0 {
		t.Fatalf("plan files written: %v", entries)
	}
}

func TestCreateRefusesWhenLocked(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	lock, err := sd.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if _, err := Create(context.Background(), sd, l, b, Request{}); !errors.Is(err, state.ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if _, err := os.Lstat(l.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("ledger written while another command held the lock")
	}
}

func TestCreateRefusesDamagedLedger(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	if err := os.WriteFile(l.Path, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Create(context.Background(), sd, l, b, Request{})
	var le *LedgerError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want *LedgerError", err)
	}
	entries, _ := os.ReadDir(filepath.Join(sd.Path, "plans"))
	if len(entries) != 0 {
		t.Fatal("plan saved despite damaged ledger")
	}
}

// FR-038: if the creation record cannot be durably stored, the command fails
// and no preview (digest) is returned. A record whose write succeeded but
// whose flush failed may still be visible later; append-only rules forbid
// removing it, and it can only ever make a plan pending (apply still needs the
// digest and full revalidation), never turn a consumed plan back into pending.
func TestCreateLedgerFailureNoPreview(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	l.Sync = func(*os.File) error { return errors.New("injected flush failure") }
	c, err := Create(context.Background(), sd, l, b, Request{})
	var le *LedgerError
	if !errors.As(err, &le) || c != nil {
		t.Fatalf("c=%v err=%v, want nil and *LedgerError", c, err)
	}
	// A write failure before any byte reaches the file leaves no record.
	sd2, l2, b2 := createEnv(t, orphanGen, modes("plan", "orphans"))
	if err := os.WriteFile(l2.Path, nil, 0o400); err != nil { // unwritable ledger
		t.Fatal(err)
	}
	if c, err := Create(context.Background(), sd2, l2, b2, Request{}); !errors.As(err, &le) || c != nil {
		t.Fatalf("unwritable ledger: c=%v err=%v", c, err)
	}
	_ = os.Chmod(l2.Path, 0o600)
	lg, rerr := l2.Read()
	if rerr != nil {
		t.Fatal(rerr)
	}
	if len(lg.Plans()) != 0 {
		t.Fatal("a plan became usable without a creation record")
	}
}

func TestCreateReconcilesInterrupted(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	lg, _ := l.Read()
	exp := buildNow.Add(time.Hour)
	for _, r := range []audit.Record{
		{Type: audit.TypePlanCreated, Plan: "20261129T110000Z-0000000000000001", Digest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Kind: audit.KindCleanup, Expires: &exp},
		{Type: audit.TypeApplyStarted, Plan: "20261129T110000Z-0000000000000001"},
	} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	c, err := Create(context.Background(), sd, l, b, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if c.Reconciled != 1 {
		t.Fatalf("reconciled = %d", c.Reconciled)
	}
	lg, _ = l.Read()
	if st := lg.Plans()["20261129T110000Z-0000000000000001"].Status(buildNow); st != audit.StatusInterrupted {
		t.Fatalf("status %s", st)
	}
}

// Pass-8 finding: reconciliation ignores an altered plan file's members and
// falls back to the recorded intents.
func TestReconcileIgnoresAlteredPlan(t *testing.T) {
	sd, l, b := createEnv(t, orphanGen, modes("plan", "orphans"))
	store, _ := OpenStore(sd)
	p := samplePlan() // members: 100
	if _, _, err := store.Save(p); err != nil {
		t.Fatal(err)
	}
	lg, _ := l.Read()
	exp := buildNow.Add(time.Hour)
	for _, r := range []audit.Record{
		{Type: audit.TypePlanCreated, Plan: p.ID, Digest: strings.Repeat("e", 64), Kind: audit.KindCleanup, Expires: &exp}, // not the file's digest
		{Type: audit.TypeApplyStarted, Plan: p.ID},
		{Type: audit.TypeIntent, Plan: p.ID, Member: &audit.Member{PID: 20, Start: buildNow, UID: 501, Category: "orphans"}, Signal: audit.SignalTerm},
	} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Create(context.Background(), sd, l, b, Request{}); err != nil {
		t.Fatal(err)
	}
	lg, _ = l.Read()
	var missing []int
	for _, r := range lg.Records {
		if r.Type == audit.TypeInterrupted && r.Plan == p.ID {
			missing = r.Missing
		}
	}
	if len(missing) != 1 || missing[0] != 20 {
		t.Fatalf("missing = %v, want [20] from intents (altered file lists 100)", missing)
	}
}
