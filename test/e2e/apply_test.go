//go:build darwin

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

func applyPolicyFor(modes, wait string) string {
	return "version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[classify]\ngrace_period = \"5s\"\n" +
		"[cleanup]\nstability_window = \"1s\"\nstability_samples = 2\napply_window = \"1s\"\napply_samples = 2\nwait = \"" + wait + "\"\n" + modes
}

const orphansApply = "[cleanup.category.orphans]\nmode = \"apply\"\n"

type applyDoc struct {
	Schema    string `json:"schema"`
	Completed bool   `json:"completed"`
	Refused   string `json:"refused"`
	Members   []struct {
		PID     int    `json:"pid"`
		Outcome string `json:"outcome"`
		Reason  string `json:"reason"`
	} `json:"members"`
}

func parseApply(t *testing.T, out string) applyDoc {
	t.Helper()
	var d applyDoc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("apply JSON: %v\n%s", err, out)
	}
	return d
}

func (d applyDoc) outcome(pid int) string {
	for _, m := range d.Members {
		if m.PID == pid {
			return m.Outcome
		}
	}
	return ""
}

// planFor creates a plan restricted to the given fixture pids and returns
// its id and digest.
func planFor(t *testing.T, e *env, pol, sd string, extra ...string) (string, string) {
	t.Helper()
	r := e.run(append([]string{"plan", "--json", "--policy", pol, "--state-dir", sd}, extra...)...)
	if r.code != 0 {
		t.Fatalf("plan: %d %s", r.code, r.stderr)
	}
	d := parsePlan(t, r.stdout)
	if d.Plan == nil {
		t.Fatalf("no plan; excluded=%+v report-only=%+v", d.Excluded, d.ReportOnly)
	}
	return d.Plan.ID, d.Plan.Digest
}

func waitExited(f *testfixture.Fixture, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !f.Alive() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !f.Alive()
}

// T046 (AP-2) + T056 (SC-004): orphans are stopped gracefully, decoys are
// untouched, and the ledger records the full sequence with the user.
func TestApplyOrphansDecoysUntouched(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	hermes := testfixture.CopyAs(t, dir, "hermes")
	tmux := testfixture.CopyAs(t, dir, "tmux")
	logs := t.TempDir()
	lg := func(n string) string { return filepath.Join(logs, n+".log") }
	marker := testfixture.CleanEnv("CLAUDECODE=1")
	orphan := testfixture.OrphanWith(t, fx, marker, "log-signals", []string{"--siglog=" + lg("orphan")})
	_, attached := testfixture.Parent(t, fx, marker, "sleep")
	daemon := testfixture.Orphan(t, hermes, testfixture.CleanEnv(), "sleep")
	text := testfixture.OrphanWith(t, fx, testfixture.CleanEnv(), "log-signals", []string{"--siglog=" + lg("text")}, "claude", "mcp")
	mux := testfixture.Orphan(t, tmux, testfixture.CleanEnv(), "sleep")
	waitPastGrace(5 * time.Second)

	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "3s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(orphan, attached, daemon, text, mux))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, orphan, attached, daemon, text, mux))
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 {
		t.Fatalf("apply: %d %s\n%s", r.code, r.stderr, r.stdout)
	}
	d := parseApply(t, r.stdout)
	if d.outcome(orphan.PID) != "done" || !d.Completed {
		t.Fatalf("orphan outcome %q: %+v", d.outcome(orphan.PID), d)
	}
	if !waitExited(orphan, 3*time.Second) {
		t.Fatal("orphan still running")
	}
	if got := testfixture.SignalLog(t, lg("orphan")); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("orphan signal log %v, want exactly [TERM]", got)
	}
	assertNoSignals(t, map[string]string{"text": lg("text")})
	for name, f := range map[string]*testfixture.Fixture{"attached": attached, "daemon": daemon, "text": text, "tmux": mux} {
		if !f.Alive() {
			t.Errorf("decoy %s (%d) was stopped", name, f.PID)
		}
	}
	// SC-004: the ledger reads plan-created, apply-started, intent, outcome,
	// apply-ended — every record naming the user — and verifies intact.
	a := e.run("audit", "--plan", id, "--json", "--state-dir", sd)
	if a.code != 0 {
		t.Fatalf("audit: %d %s", a.code, a.stdout)
	}
	var doc struct {
		Records []struct {
			Type string `json:"type"`
			User struct {
				UID int `json:"uid"`
			} `json:"user"`
		} `json:"records"`
	}
	if err := json.Unmarshal([]byte(a.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, rec := range doc.Records {
		types = append(types, rec.Type)
		if rec.User.UID != os.Getuid() {
			t.Errorf("record %s names uid %d", rec.Type, rec.User.UID)
		}
	}
	if strings.Join(types, ",") != "plan-created,apply-started,intent,outcome,apply-ended" {
		t.Fatalf("ledger sequence %v", types)
	}
}

// T047 (AP-3): a planned process that replaces its program in place (same
// pid and start time) is recorded identity_mismatch and never signalled.
func TestApplyExecInPlaceMismatch(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	other := testfixture.CopyAs(t, dir, "fixture-replaced")
	trig := filepath.Join(t.TempDir(), "go")
	log := filepath.Join(t.TempDir(), "sig.log")
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "exec-on",
		[]string{"--trigger=" + trig, "--exec-as=" + other, "--siglog=" + log})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "2s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(f))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, f))
	if err := os.WriteFile(trig, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if li, err := proc.ReadIdentity(f.PID); err == nil && strings.HasSuffix(li.Exe, "fixture-replaced") {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.stderr)
	}
	if o := parseApply(t, r.stdout).outcome(f.PID); o != "identity_mismatch" {
		t.Fatalf("outcome %q, want identity_mismatch\n%s", o, r.stdout)
	}
	time.Sleep(300 * time.Millisecond)
	assertNoSignals(t, map[string]string{"replaced": log})
	if li, err := proc.ReadIdentity(f.PID); err != nil || !strings.HasSuffix(li.Exe, "fixture-replaced") {
		t.Fatalf("replaced process must still run: %v %v", li, err)
	}
}

// T048 (SC-005): refusals send no signal.
func TestApplyRefusals(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	log := filepath.Join(t.TempDir(), "sig.log")
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "log-signals", []string{"--siglog=" + log})
	waitPastGrace(5 * time.Second)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "2s"))
	fresh := func() (string, string, string) {
		sd := stateDir(t)
		id, digest := planFor(t, e, pol, sd, "--only", pidList(f))
		mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, f))
		return sd, id, digest
	}
	expect := func(name string, want int, args ...string) {
		t.Helper()
		r := e.run(args...)
		if r.code != want {
			t.Errorf("%s: exit %d, want %d\n%s%s", name, r.code, want, r.stdout, r.stderr)
		}
	}
	sd, id, digest := fresh()
	expect("wrong digest", 5, "apply", id, "--digest", strings.Repeat("0", 64), "--policy", pol, "--state-dir", sd)
	expect("prefix digest", 5, "apply", id, "--digest", digest[:16], "--policy", pol, "--state-dir", sd)

	planFile := filepath.Join(sd, "plans", id+".json")
	b, _ := os.ReadFile(planFile)
	_ = os.WriteFile(planFile, []byte(strings.Replace(string(b), `"wait":"2s"`, `"wait":"3s"`, 1)), 0o600)
	expect("altered plan", 5, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)

	sd, id, digest = fresh()
	changed := filepath.Join(t.TempDir(), "changed.toml")
	_ = os.WriteFile(changed, []byte(applyPolicyFor(orphansApply, "4s")), 0o600)
	expect("changed policy", 5, "apply", id, "--digest", digest, "--policy", changed, "--state-dir", sd)

	sd, id, digest = fresh()
	led := filepath.Join(sd, "audit.jsonl")
	raw, _ := os.ReadFile(led)
	_ = os.WriteFile(led, []byte(strings.Replace(string(raw), `"plan-created"`, `"plan-createe"`, 1)), 0o600)
	expect("damaged ledger", 7, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)

	sd, id, digest = fresh()
	_ = os.Remove(filepath.Join(sd, "audit.jsonl"))
	expect("deleted ledger (anchor remains)", 7, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)
	_ = os.Remove(filepath.Join(sd, "audit.head"))
	expect("deleted ledger and anchor", 5, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)

	time.Sleep(300 * time.Millisecond)
	assertNoSignals(t, map[string]string{"orphan": log})
	if !f.Alive() {
		t.Fatal("fixture stopped by a refused apply")
	}
	// Expiry is covered by internal/execute TestAuthorizeRefusals (plan_expiry
	// cannot be shorter than 1m, too slow for e2e).
}

// T049 (SC-007): of two simultaneous applies exactly one proceeds.
func TestConcurrentApplyOneProceeds(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	log := filepath.Join(t.TempDir(), "sig.log")
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "ignore-term", []string{"--siglog=" + log})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "6s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(f))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, f))
	first := exec.Command(binary, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)
	first.Env = e.vars()
	if err := first.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second) // first holds the lock during its samples and wait
	second := e.run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)
	_ = first.Wait()
	if second.code != 6 {
		t.Fatalf("second apply exit %d, want 6 (busy)\n%s", second.code, second.stderr)
	}
	if first.ProcessState.ExitCode() != 0 {
		t.Fatalf("first apply exit %d", first.ProcessState.ExitCode())
	}
	if got := testfixture.SignalLog(t, log); len(got) != 1 {
		t.Fatalf("signal log %v, want exactly one TERM", got)
	}
}

// T050 (SC-006): an apply killed mid-wait is reconciled as interrupted on
// the next plan and never resumed.
func TestApplyKilledThenInterrupted(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	log := filepath.Join(t.TempDir(), "sig.log")
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "ignore-term", []string{"--siglog=" + log})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "60s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(f))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, f))
	ap := exec.Command(binary, "apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)
	ap.Env = e.vars()
	if err := ap.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && len(testfixture.SignalLog(t, log)) == 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if len(testfixture.SignalLog(t, log)) != 1 {
		t.Fatal("apply never signalled the fixture")
	}
	_ = ap.Process.Kill() // our own agent-reaper child, mid-wait
	_ = ap.Wait()
	r := e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(f))
	if r.code != 0 {
		t.Fatalf("plan after crash: %d %s", r.code, r.stderr)
	}
	a := e.run("audit", "--plan", id, "--outcome", "interrupted", "--json", "--state-dir", sd)
	if !strings.Contains(a.stdout, `"interrupted"`) {
		t.Fatalf("no interrupted record:\n%s", a.stdout)
	}
	again := e.run("apply", id, "--digest", digest, "--policy", pol, "--state-dir", sd)
	if again.code != 5 || !strings.Contains(again.stdout, "interrupted") {
		t.Fatalf("resume attempt: %d %s", again.code, again.stdout)
	}
	time.Sleep(300 * time.Millisecond)
	if got := testfixture.SignalLog(t, log); len(got) != 1 {
		t.Fatalf("fixture re-signalled: %v", got)
	}
	if !f.Alive() {
		t.Fatal("ignore-term fixture must still run (no forced termination)")
	}
}

// T051: a process ignoring TERM is recorded survived and is not killed;
// plus the 50-member SC-010 timing.
func TestApplyIgnoreTermSurvives(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	log := filepath.Join(t.TempDir(), "sig.log")
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "ignore-term", []string{"--siglog=" + log})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "2s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(f))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, f))
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.stderr)
	}
	if o := parseApply(t, r.stdout).outcome(f.PID); o != "survived" {
		t.Fatalf("outcome %q, want survived", o)
	}
	if !f.Alive() {
		t.Fatal("survivor was terminated")
	}
	if got := testfixture.SignalLog(t, log); len(got) != 1 || got[0] != "TERM" {
		t.Fatalf("signal log %v", got)
	}
}

func TestApplyFiftyMembersTiming(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	root := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "tree", []string{"--children=49"})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor(orphansApply, "3s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(root))
	members := fixtureTree(t, root)
	if len(members) != 50 {
		t.Fatalf("fixture tree has %d processes, want 50", len(members))
	}
	mustBeFixtureOnlyPlan(t, sd, id, members)
	start := time.Now()
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	elapsed := time.Since(start)
	if r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.stderr)
	}
	d := parseApply(t, r.stdout)
	if len(d.Members) != 50 {
		t.Fatalf("members %d", len(d.Members))
	}
	for _, m := range d.Members {
		if m.Outcome != "done" && m.Outcome != "gone" {
			t.Errorf("member %d: %s (%s)", m.PID, m.Outcome, m.Reason)
		}
	}
	if limit := 1*time.Second + 3*time.Second + 10*time.Second; elapsed > limit {
		t.Fatalf("SC-010 apply half: %s > %s", elapsed, limit)
	}
	t.Logf("SC-010 apply half: 50 members in %s", elapsed.Round(time.Millisecond))
}

// T055: a selected runaway re-qualifies on its threshold and is stopped.
func TestApplyRunaway(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	hog := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "hog", []string{"--rss-mib=160", "--spin"})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(applyPolicyFor("[cleanup.runaway]\nrss_mib = 64\n"+orphansApply+"[cleanup.category.runaways]\nmode = \"apply\"\n", "3s"))
	id, digest := planFor(t, e, pol, sd, "--only", pidList(hog), "--runaway", pidList(hog))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, hog))
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 {
		t.Fatalf("apply: %d %s", r.code, r.stderr)
	}
	if o := parseApply(t, r.stdout).outcome(hog.PID); o != "done" {
		t.Fatalf("runaway outcome %q\n%s", o, r.stdout)
	}
	if !waitExited(hog, 3*time.Second) {
		t.Fatal("runaway still running")
	}
}
