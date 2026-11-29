package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func privateStateDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func writePolicy(t *testing.T, src string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const planPolicy = "version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[cleanup]\nstability_window = \"1s\"\nstability_samples = 2\n[cleanup.category.orphans]\nmode = \"apply\"\n"

func orphanSnapshot() *proc.Snapshot {
	p := proc.FakeProcess(100, 1, os.Getuid(), "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, "CLAUDECODE")
	return proc.NewFakeSnapshot(1, os.Getuid(), time.Now(), p)
}

func TestPlanCreateListShowAudit(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	sd := privateStateDir(t)
	pol := writePolicy(t, planPolicy)
	code, so, se := run("plan", "--json", "--policy", pol, "--state-dir", sd)
	if code != ExitOK {
		t.Fatalf("plan: %d %s", code, se)
	}
	var doc struct {
		Schema string `json:"schema"`
		Plan   *struct {
			ID     string `json:"id"`
			Digest string `json:"digest"`
		} `json:"plan"`
		ApplyCommand string `json:"apply_command"`
		ApplyNote    string `json:"apply_note"`
	}
	if err := json.Unmarshal([]byte(so), &doc); err != nil || doc.Plan == nil || len(doc.Plan.Digest) != 64 {
		t.Fatalf("plan json: %v\n%s", err, so)
	}
	if doc.ApplyCommand != "" || !strings.Contains(doc.ApplyNote, "not available") {
		t.Fatalf("increment A must not offer apply: %+v", doc)
	}
	code, so, _ = run("plan", "list", "--state-dir", sd)
	if code != ExitOK || !strings.Contains(so, doc.Plan.ID) || !strings.Contains(so, "pending") {
		t.Fatalf("plan list: %d\n%s", code, so)
	}
	code, so, _ = run("plan", "show", doc.Plan.ID, "--state-dir", sd)
	if code != ExitOK || !strings.Contains(so, doc.Plan.Digest) {
		t.Fatalf("plan show: %d\n%s", code, so)
	}
	code, so, _ = run("audit", "--state-dir", sd, "--plan", doc.Plan.ID)
	if code != ExitOK || !strings.Contains(so, "plan-created") {
		t.Fatalf("audit: %d\n%s", code, so)
	}
}

func TestPlanUsageErrors(t *testing.T) {
	sd := privateStateDir(t)
	for _, args := range [][]string{
		{"plan", "--only", "abc"},
		{"plan", "--only", "1"},
		{"plan", "--runaway", "0"},
		{"plan", "--state-dir", "relative/dir"},
		{"plan", "list", "--only", "5", "--state-dir", sd},
		{"plan", "show"},
		{"plan", "bogus"},
		{"audit", "extra"},
		{"audit", "--outcome", "vaporised"},
		{"audit", "--since", "yesterday"},
		{"plan", "--verdict", "unknown"},
	} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want usage", args, code)
		}
	}
}

func TestPlanShowUnknown(t *testing.T) {
	sd := privateStateDir(t)
	if code, _, _ := run("plan", "show", "20261129T120000Z-0123456789abcdef", "--state-dir", sd); code != ExitNotFound {
		t.Errorf("unknown plan: %d", code)
	}
	if code, _, _ := run("plan", "show", "../../etc", "--state-dir", sd); code != ExitNotFound {
		t.Errorf("invalid id: %d", code)
	}
}

func TestPlanRefusesUnsafeStateDir(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	d := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(d, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(d, 0o755)
	if code, _, se := run("plan", "--policy", writePolicy(t, planPolicy), "--state-dir", d); code != ExitRefused || !strings.Contains(se, "accessible to other users") {
		t.Errorf("open state dir: %d %s", code, se)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if code, _, _ := run("plan", "--policy", writePolicy(t, planPolicy), "--state-dir", missing); code != ExitRefused {
		t.Errorf("missing explicit state dir: %d", code)
	}
	if _, err := os.Lstat(missing); err == nil {
		t.Error("explicit state dir was created")
	}
}

func TestReadOnlyCommandsWithoutStateDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", "")
	if code, so, _ := run("plan", "list"); code != ExitOK || !strings.Contains(so, "No saved plans") {
		t.Errorf("plan list: %d %s", code, so)
	}
	if code, so, _ := run("audit"); code != ExitOK || !strings.Contains(so, "No audit records") {
		t.Errorf("audit: %d %s", code, so)
	}
	entries, _ := os.ReadDir(os.Getenv("HOME"))
	if len(entries) != 0 {
		t.Errorf("read-only commands created %v", entries)
	}
}

func TestAuditDamagedLedgerExit7(t *testing.T) {
	sd := privateStateDir(t)
	if err := os.WriteFile(filepath.Join(sd, "audit.jsonl"), []byte("{bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, so, _ := run("audit", "--state-dir", sd); code != ExitLedger || !strings.Contains(so, "ledger: line 1") {
		t.Errorf("damaged ledger: %d %s", code, so)
	}
	withFake(t, orphanSnapshot(), nil)
	if code, _, _ := run("plan", "--policy", writePolicy(t, planPolicy), "--state-dir", sd); code != ExitLedger {
		t.Errorf("plan on damaged ledger: %d", code)
	}
}

// Pass-1 finding: a partial tail seen while a writer finishes must be
// re-read when the lock turns out free; only a persistent partial tail is
// damage, and a held lock means "in progress".
func TestAuditViewPartialTail(t *testing.T) {
	complete := &audit.Log{Records: []audit.Record{{Seq: 1}}}
	partial := &audit.Log{PartialTail: true, TailLine: 2}
	seq := func(ls ...*audit.Log) func() (*audit.Log, error) {
		i := 0
		return func() (*audit.Log, error) { l := ls[i]; i++; return l, nil }
	}
	lg, probs, inProg, err := auditView(seq(partial, complete), func() bool { return false })
	if err != nil || len(probs) != 0 || inProg || lg != complete {
		t.Fatalf("finished writer: probs=%v inProg=%v err=%v", probs, inProg, err)
	}
	_, probs, inProg, _ = auditView(seq(partial, partial), func() bool { return false })
	if len(probs) != 1 || inProg {
		t.Fatalf("persistent partial tail: probs=%v inProg=%v", probs, inProg)
	}
	viewRetryDelay = 0
	_, probs, inProg, _ = auditView(seq(partial, partial, partial), func() bool { return true })
	if len(probs) != 0 || !inProg {
		t.Fatalf("held lock: probs=%v inProg=%v", probs, inProg)
	}
}

// Pass-1 finding: unexpected plan-store names are sanitized for output.
func TestPlanListSanitizesNames(t *testing.T) {
	sd := privateStateDir(t)
	tok := "ghp_" + strings.Repeat("Z9y8X7w6", 5)
	if err := os.MkdirAll(filepath.Join(sd, "plans"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sd, "plans", tok+".txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"plan", "list", "--state-dir", sd}, {"plan", "list", "--json", "--state-dir", sd}} {
		_, so, _ := run(args...)
		if strings.Contains(so, tok) || !strings.Contains(so, "invalid") {
			t.Errorf("%v: raw filename or missing row:\n%s", args, so)
		}
	}
}

// Pass-3 finding: an altered plan file's contents are never rendered.
func TestPlanShowWithholdsTamperedPlan(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	sd := privateStateDir(t)
	_, so, se := run("plan", "--json", "--policy", writePolicy(t, planPolicy), "--state-dir", sd)
	var doc struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(so), &doc); err != nil || doc.Plan.ID == "" {
		t.Fatalf("plan: %v %s", err, se)
	}
	path := filepath.Join(sd, "plans", doc.Plan.ID+".json")
	b, _ := os.ReadFile(path)
	tok := "ghp_" + strings.Repeat("M5n6B7v8", 5)
	tampered := strings.Replace(string(b), `"detached idle worker past grace with no protection"`, `"`+tok+`"`, 1)
	if tampered == string(b) {
		t.Fatal("tamper anchor not found")
	}
	if err := os.WriteFile(path, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"plan", "show", doc.Plan.ID, "--state-dir", sd}, {"plan", "show", doc.Plan.ID, "--json", "--state-dir", sd}} {
		code, so, _ := run(args...)
		if code != ExitRefused || strings.Contains(so, tok) || !strings.Contains(so, "invalid") {
			t.Errorf("%v: exit %d\n%s", args, code, so)
		}
	}
}

// Pass-4 finding: doctor inspects the state directory given with --state-dir.
func TestDoctorStateDirFlag(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	sd := privateStateDir(t)
	code, so, se := run("doctor", "--json", "--state-dir", sd)
	if code != ExitOK || !strings.Contains(so, `"cleanup-state"`) || !strings.Contains(so, "private to the invoking user") {
		t.Fatalf("doctor --state-dir: %d %s %s", code, so, se)
	}
	if err := os.Chmod(sd, 0o755); err != nil {
		t.Fatal(err)
	}
	_, so, _ = run("doctor", "--state-dir", sd)
	if !strings.Contains(so, "refuse") {
		t.Fatalf("doctor must report the unusable selected state dir:\n%s", so)
	}
}

// Pass-5 finding: views tolerate a concurrent writer — a plan file whose
// creation record is not yet written, and a partial ledger tail, while the
// state lock is held, are "in progress", not invalid/damaged.
func TestPlanViewsDuringActiveWriter(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	sdPath := privateStateDir(t)
	_, so, _ := run("plan", "--json", "--policy", writePolicy(t, planPolicy), "--state-dir", sdPath)
	var doc struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(so), &doc); err != nil || doc.Plan.ID == "" {
		t.Fatalf("plan: %v", err)
	}
	ledger := filepath.Join(sdPath, "audit.jsonl")
	// Simulate "file published, record not yet appended": move the ledger
	// aside and leave a partial record as an in-flight append.
	if err := os.WriteFile(ledger, []byte(`{"v":1,"seq":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A first-ever creation has no anchor yet.
	if err := os.Remove(filepath.Join(sdPath, "audit.head")); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(sdPath, false)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := sd.Lock()
	if err != nil {
		t.Fatal(err)
	}
	code, so, se := run("plan", "list", "--state-dir", sdPath)
	if code != ExitOK || !strings.Contains(so, "in-progress") || strings.Contains(so, "can never be applied") {
		t.Fatalf("plan list during writer: %d\n%s\n%s", code, so, se)
	}
	if code, so, _ := run("plan", "show", doc.Plan.ID, "--state-dir", sdPath); code != ExitRefused || !strings.Contains(so, "in-progress") {
		t.Fatalf("plan show during writer: %d\n%s", code, so)
	}
	_ = lock.Release()
	if code, _, _ := run("plan", "list", "--state-dir", sdPath); code != ExitLedger {
		t.Fatalf("persistent partial tail after the writer left must be damage: %d", code)
	}
}

// Pass-5 finding: an existing but untrusted plan file is refused (exit 5)
// without rendering contents, not reported as absent.
func TestPlanShowUntrustedFileRefused(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	sd := privateStateDir(t)
	_, so, _ := run("plan", "--json", "--policy", writePolicy(t, planPolicy), "--state-dir", sd)
	var doc struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"plan"`
	}
	_ = json.Unmarshal([]byte(so), &doc)
	path := filepath.Join(sd, "plans", doc.Plan.ID+".json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	code, so, _ := run("plan", "show", doc.Plan.ID, "--state-dir", sd)
	if code != ExitRefused || !strings.Contains(so, "invalid") || strings.Contains(so, "detached idle worker") {
		t.Fatalf("untrusted file: %d\n%s", code, so)
	}
}

// Pass-8 finding: an inconsistent ledger/anchor snapshot (no partial tail)
// is retried while a writer holds the lock; persistent problems without a
// writer are damage.
func TestAuditViewRetriesAnchorMismatch(t *testing.T) {
	viewRetryDelay = 0
	// The state a concurrent append produces with anchor-first reads: the
	// ledger is ahead of the anchor (transient).
	mismatch := &audit.Log{Problems: []audit.Problem{{Line: 5, Msg: "ledger anchor is stale (3 of 5 records)", Transient: true}}}
	ok := &audit.Log{Records: []audit.Record{{Seq: 1}}}
	seq := func(ls ...*audit.Log) func() (*audit.Log, error) {
		i := 0
		return func() (*audit.Log, error) { l := ls[i]; i++; return l, nil }
	}
	if lg, probs, inProg, _ := auditView(seq(mismatch, ok), func() bool { return true }); lg != ok || len(probs) != 0 || inProg {
		t.Fatalf("writer finished during retry: probs=%v inProg=%v", probs, inProg)
	}
	if _, probs, inProg, _ := auditView(seq(mismatch, mismatch, mismatch), func() bool { return true }); len(probs) != 0 || !inProg {
		t.Fatalf("persistent mismatch under an active writer: probs=%v inProg=%v", probs, inProg)
	}
	if _, probs, inProg, _ := auditView(seq(mismatch, mismatch), func() bool { return false }); len(probs) != 1 || inProg {
		t.Fatalf("persistent mismatch without a writer: probs=%v inProg=%v", probs, inProg)
	}
}

func TestPlanListRefusesSymlinkedPlansDir(t *testing.T) {
	sd := privateStateDir(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(sd, "plans")); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("plan", "list", "--state-dir", sd); code != ExitRefused {
		t.Fatalf("symlinked plans dir: exit %d", code)
	}
}

// Pass-9 finding: permanent damage is reported even while a writer holds the
// lock; only transient states are retried / shown as in progress.
func TestAuditViewKeepsPermanentProblemsUnderLock(t *testing.T) {
	viewRetryDelay = 0
	damaged := &audit.Log{Problems: []audit.Problem{{Line: 2, Msg: "hash chain broken"}}, PartialTail: true, TailLine: 4}
	reads := 0
	read := func() (*audit.Log, error) { reads++; return damaged, nil }
	_, probs, inProg, err := auditView(read, func() bool { return true })
	if err != nil || inProg || len(probs) != 2 {
		t.Fatalf("permanent damage under lock: probs=%v inProg=%v err=%v", probs, inProg, err)
	}
	if reads != 1 {
		t.Fatalf("permanent damage must not be retried: %d reads", reads)
	}
}

// Pass-10 finding: damage is concluded only from a read taken after the lock
// was observed free.
func TestAuditViewRereadsAfterLockFree(t *testing.T) {
	viewRetryDelay = 0
	partial := &audit.Log{PartialTail: true, TailLine: 2}
	complete := &audit.Log{Records: []audit.Record{{Seq: 1}}}
	reads := []*audit.Log{partial, partial, complete}
	i := 0
	read := func() (*audit.Log, error) { l := reads[i]; i++; return l, nil }
	heldSeq := []bool{true, false}
	h := 0
	held := func() bool {
		v := heldSeq[h]
		if h < len(heldSeq)-1 {
			h++
		}
		return v
	}
	lg, probs, inProg, err := auditView(read, held)
	if err != nil || lg != complete || len(probs) != 0 || inProg {
		t.Fatalf("writer finished after a held probe: probs=%v inProg=%v err=%v", probs, inProg, err)
	}
}

// Pass-11 finding: with a damaged ledger, plan show never renders contents,
// even when the plan file matches its (possibly forged) creation record.
func TestPlanShowWithholdsWhenLedgerDamaged(t *testing.T) {
	withFake(t, orphanSnapshot(), nil)
	sd := privateStateDir(t)
	_, so, _ := run("plan", "--json", "--policy", writePolicy(t, planPolicy), "--state-dir", sd)
	var doc struct {
		Plan struct {
			ID string `json:"id"`
		} `json:"plan"`
	}
	_ = json.Unmarshal([]byte(so), &doc)
	if err := os.WriteFile(filepath.Join(sd, "audit.head"), []byte(`{"v":1,"seq":9,"hash":"`+strings.Repeat("0", 64)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, so, _ := run("plan", "show", doc.Plan.ID, "--json", "--state-dir", sd)
	if code != ExitLedger || strings.Contains(so, "detached idle worker") || !strings.Contains(so, "unverified") {
		t.Fatalf("damaged ledger: exit %d\n%s", code, so)
	}
}
