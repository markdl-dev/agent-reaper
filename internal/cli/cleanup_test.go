package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/execute"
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
	if runtime.GOOS == "darwin" {
		if doc.ApplyCommand != "agent-reaper apply "+doc.Plan.ID+" --digest "+doc.Plan.Digest {
			t.Fatalf("apply-mode plan must print the exact apply command: %+v", doc)
		}
	} else if doc.ApplyCommand != "" || !strings.Contains(doc.ApplyNote, "unavailable") {
		t.Fatalf("apply must be reported unavailable on %s: %+v", runtime.GOOS, doc)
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
		{"plan", "--escalate", "x", "--only", "5"},
		{"plan", "--escalate", "x", "--runaway", "5"},
		{"plan", "list", "--escalate", "x"},
		{"plan", "--escalate="},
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

// ---- apply (increment B) with fakes: no real process is ever signalled ----

type cliWatcher struct{ exits []int }

func (w *cliWatcher) Add(int) error                     { return nil }
func (w *cliWatcher) Pending() ([]execute.Event, error) { return nil, nil }
func (w *cliWatcher) Wait(time.Duration) ([]execute.Event, error) {
	var evs []execute.Event
	for _, pid := range w.exits {
		evs = append(evs, execute.Event{PID: pid, Kind: execute.EventExit})
	}
	w.exits = nil
	return evs, nil
}
func (w *cliWatcher) Close() error { return nil }

type cliProber struct{ snap *proc.Snapshot }

func (p cliProber) Identity(pid int) (*proc.LiveIdentity, error) {
	q := p.snap.Processes[pid]
	if q == nil {
		return nil, proc.ErrGone
	}
	return &proc.LiveIdentity{PID: q.PID, PPID: q.PPID, PGID: q.PGID, UID: q.UID, StartTime: q.StartTime, Exe: q.Executable, Comm: q.Comm, State: q.State}, nil
}
func (p cliProber) Table() (map[int]proc.LiveIdentity, error) {
	out := map[int]proc.LiveIdentity{}
	for pid := range p.snap.Processes {
		id, _ := p.Identity(pid)
		out[pid] = *id
	}
	return out, nil
}

type cliSigner struct {
	sent []int
	w    *cliWatcher
}

func (s *cliSigner) Signal(pid int, _ syscall.Signal) error {
	s.sent = append(s.sent, pid)
	s.w.exits = append(s.w.exits, pid)
	return nil
}

func withApplyFakes(t *testing.T, snap *proc.Snapshot, watchErr error) *cliSigner {
	t.Helper()
	withFake(t, snap, nil)
	w := &cliWatcher{}
	s := &cliSigner{w: w}
	ow, op, os_ := newWatcher, newProber, newSigner
	t.Cleanup(func() { newWatcher, newProber, newSigner = ow, op, os_ })
	newWatcher = func() (execute.Watcher, error) {
		if watchErr != nil {
			return nil, watchErr
		}
		return w, nil
	}
	newProber = func() execute.Prober { return cliProber{snap: snap} }
	newSigner = func() execute.Signaller { return s }
	return s
}

const applyPolicyTOML = "version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[cleanup]\nstability_window = \"1s\"\nstability_samples = 2\napply_window = \"1s\"\napply_samples = 2\nwait = \"1s\"\n[cleanup.category.orphans]\nmode = \"apply\"\n"

func createdPlan(t *testing.T, sd, pol string) (string, string) {
	t.Helper()
	code, so, se := run("plan", "--json", "--policy", pol, "--state-dir", sd)
	var doc struct {
		Plan struct {
			ID     string `json:"id"`
			Digest string `json:"digest"`
		} `json:"plan"`
	}
	if err := json.Unmarshal([]byte(so), &doc); code != ExitOK || err != nil || doc.Plan.ID == "" {
		t.Fatalf("plan: %d %v %s", code, err, se)
	}
	return doc.Plan.ID, doc.Plan.Digest
}

func TestApplyCommand(t *testing.T) {
	snap := orphanSnapshot()
	s := withApplyFakes(t, snap, nil)
	sd, pol := privateStateDir(t), writePolicy(t, applyPolicyTOML)
	id, digest := createdPlan(t, sd, pol)
	code, so, se := run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if code != ExitOK || fmt.Sprint(s.sent) != "[100]" || !strings.Contains(so, `"outcome": "done"`) {
		t.Fatalf("apply: %d sent=%v\n%s\n%s", code, s.sent, so, se)
	}
	if code, so, _ := run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd); code != ExitRefused || !strings.Contains(so, "already applied") {
		t.Fatalf("second apply: %d %s", code, so)
	}
	if len(s.sent) != 1 {
		t.Fatalf("refused apply signalled: %v", s.sent)
	}
	_, so, _ = run("audit", "--state-dir", sd, "--json")
	if !strings.Contains(so, `"plan-refused"`) || !strings.Contains(so, `"intent"`) {
		t.Fatalf("audit: %s", so)
	}
}

func TestApplyRefusalsCLI(t *testing.T) {
	snap := orphanSnapshot()
	s := withApplyFakes(t, snap, nil)
	sd, pol := privateStateDir(t), writePolicy(t, applyPolicyTOML)
	id, _ := createdPlan(t, sd, pol)
	for name, args := range map[string][]string{
		"missing digest": {"apply", id},
		"empty digest":   {"apply", id, "--digest", ""},
		"wrong digest":   {"apply", id, "--digest", strings.Repeat("0", 64)},
		"unknown plan":   {"apply", "20261129T120000Z-0123456789abcdef", "--digest", strings.Repeat("0", 64)},
		"malformed id":   {"apply", "../../etc", "--digest", "x"},
	} {
		code, so, _ := run(append(args, "--policy", pol, "--state-dir", sd)...)
		if code != ExitRefused || !strings.Contains(so, "refused:") {
			t.Errorf("%s: exit %d\n%s", name, code, so)
		}
	}
	if len(s.sent) != 0 {
		t.Fatalf("refusals signalled: %v", s.sent)
	}
	_, so, _ := run("audit", "--state-dir", sd, "--json")
	if n := strings.Count(so, `"plan-refused"`); n != 5 {
		t.Fatalf("refusal records = %d, want 5\n%s", n, so)
	}
	if code, _, _ := run("apply", "--policy", pol, "--state-dir", sd); code != ExitUsage {
		t.Fatalf("apply without id: %d", code)
	}
}

func TestApplyCapabilityAndLockAndLedger(t *testing.T) {
	snap := orphanSnapshot()
	unsupported := withApplyFakes(t, snap, execute.ErrUnsupported)
	sd, pol := privateStateDir(t), writePolicy(t, applyPolicyTOML)
	id, digest := createdPlan(t, sd, pol)
	if code, so, _ := run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd); code != ExitRefused || !strings.Contains(so, "unavailable") {
		t.Fatalf("no watcher: %d %s", code, so)
	}
	if len(unsupported.sent) != 0 {
		t.Fatalf("capability refusal signalled: %v", unsupported.sent)
	}
	s := withApplyFakes(t, snap, nil)
	st, err := state.Open(sd, false)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := st.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd); code != ExitBusy {
		t.Fatalf("locked: %d", code)
	}
	_ = lock.Release()
	f, _ := os.OpenFile(filepath.Join(sd, "audit.jsonl"), os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = f.WriteString("{broken\n")
	_ = f.Close()
	if code, _, _ := run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd); code != ExitLedger {
		t.Fatalf("damaged ledger: %d", code)
	}
	if len(s.sent) != 0 {
		t.Fatalf("signals sent: %v", s.sent)
	}
}

type brokenStdout struct{}

func (brokenStdout) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// Pass-2 finding: a refusal whose output cannot be written is a runtime error.
func TestApplyRefusalOutputFailure(t *testing.T) {
	snap := orphanSnapshot()
	withApplyFakes(t, snap, nil)
	sd, pol := privateStateDir(t), writePolicy(t, applyPolicyTOML)
	id, _ := createdPlan(t, sd, pol)
	var se bytes.Buffer
	if code := Main([]string{"apply", id, "--digest", "x", "--policy", pol, "--state-dir", sd}, brokenStdout{}, &se); code != ExitRuntime {
		t.Fatalf("exit %d, want runtime error", code)
	}
	t.Setenv("HOME", t.TempDir())
	if code := Main([]string{"apply", id, "--digest", "x", "--policy", pol}, brokenStdout{}, &se); code != ExitRuntime {
		t.Fatalf("no-state refusal: exit %d", code)
	}
}

type denyWatcher struct{ cliWatcher }

func (denyWatcher) Add(int) error { return errors.New("operation not permitted") }

// Pass-3 findings: availability probes a real registration, and a refused
// apply on a clean install is still recorded in the default state dir.
func TestApplyAvailabilityAndCleanInstallRefusal(t *testing.T) {
	snap := orphanSnapshot()
	withApplyFakes(t, snap, nil)
	newWatcher = func() (execute.Watcher, error) { return &denyWatcher{}, nil }
	if av := applyAvailability(); av.Available || !strings.Contains(av.Reason, "not permitted") {
		t.Fatalf("availability = %+v", av)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", "")
	pol := writePolicy(t, applyPolicyTOML)
	if code, _, _ := run("apply", "20261129T120000Z-0123456789abcdef", "--digest", strings.Repeat("0", 64), "--policy", pol); code != ExitRefused {
		t.Fatalf("exit %d", code)
	}
	if code, so, _ := run("audit", "--json"); code != ExitOK || !strings.Contains(so, `"plan-refused"`) {
		t.Fatalf("refusal not recorded on a clean install: %d %s", code, so)
	}
}

// Pass-1 finding (increment C): plan --escalate is refused, and recorded,
// where exit/exec watching is unavailable.
func TestEscalateRefusedWithoutWatching(t *testing.T) {
	snap := orphanSnapshot()
	withApplyFakes(t, snap, execute.ErrUnsupported)
	sd, pol := privateStateDir(t), writePolicy(t, applyPolicyTOML)
	id, _ := createdPlan(t, sd, pol)
	code, so, _ := run("plan", "--escalate", id, "--policy", pol, "--state-dir", sd)
	if code != ExitRefused || !strings.Contains(so, "capability unavailable") {
		t.Fatalf("escalate without watching: %d %s", code, so)
	}
	if _, so, _ := run("audit", "--state-dir", sd, "--json"); !strings.Contains(so, "escalation refused: capability unavailable") {
		t.Fatalf("refusal not recorded:\n%s", so)
	}
}
