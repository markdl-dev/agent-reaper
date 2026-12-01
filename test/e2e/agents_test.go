package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

type agentEntryDoc struct {
	Identity struct {
		PID int `json:"pid"`
	} `json:"identity"`
	Flags       []string `json:"flags"`
	Exceeded    []string `json:"exceeded"`
	Candidate   string   `json:"candidate"`
	Reason      string   `json:"candidate_reason"`
	Suggestion  string   `json:"suggestion"`
	ModePermits *bool    `json:"mode_permits"`
	OpenFiles   valueDoc `json:"open_files"`
}

type agentViewDoc struct {
	Avail        string          `json:"availability"`
	Reason       string          `json:"reason"`
	Entries      []agentEntryDoc `json:"entries"`
	RunawaysMode string          `json:"runaways_mode"`
}

func agentView(t *testing.T, d statusDoc) agentViewDoc {
	t.Helper()
	var v agentViewDoc
	if err := json.Unmarshal(d.Sample["agents"], &v); err != nil {
		t.Fatalf("sample.agents: %v\n%s", err, d.Sample["agents"])
	}
	return v
}

func (v agentViewDoc) entry(t *testing.T, pid int) agentEntryDoc {
	t.Helper()
	for _, e := range v.Entries {
		if e.Identity.PID == pid {
			return e
		}
	}
	t.Fatalf("pid %d not in the agent view", pid)
	return agentEntryDoc{}
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// T038 / SC-009, SC-008 (agents) — fixture agent processes over lowered
// runaway thresholds are flagged with the threshold; the `plan --runaway`
// suggestion appears only for runaway candidates; status and watch create no
// plan, write no ledger record and signal nothing; planted secrets in a
// fixture's argv and executable path never appear in any output or history.
func TestAgentViewFlags(t *testing.T) {
	if !darwin() {
		t.Skip("runaway-candidate fixtures are verified on macOS (F01 Linux collector is partial)")
	}
	e := newEnv(t)
	const secret = "ghp_" + "Qw3Er5Ty7Ui9Op1As3Df5Gh7Jk9Lz1Xc3Vb"
	secretDir := filepath.Join(t.TempDir(), "bin-"+secret)
	if err := os.Mkdir(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fx := testfixture.CopyAs(t, secretDir, "fixture")
	logs := t.TempDir()
	lg := func(n string) string { return filepath.Join(logs, n+".log") }
	ready := func(n string) string { return filepath.Join(logs, n+".ready") }
	marker := testfixture.CleanEnv("CLAUDECODE=1")

	files := testfixture.OrphanWith(t, fx, marker, "files",
		[]string{"--n=40", "--ready=" + ready("files"), "--siglog=" + lg("files")}, "--token="+secret)
	alloc := testfixture.OrphanWith(t, fx, marker, "alloc",
		[]string{"--n=96", "--ready=" + ready("alloc"), "--siglog=" + lg("alloc")}, "--token="+secret)
	hog := testfixture.OrphanWith(t, fx, marker, "hog", []string{"--rss-mib=80", "--spin", "--siglog=" + lg("hog")})
	_, attached := testfixture.Parent(t, fx, marker, "hog") // live parent: 64 MiB, not a candidate
	testfixture.WaitReady(t, ready("files"))
	testfixture.WaitReady(t, ready("alloc"))
	waitPastGrace(5 * time.Second)

	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[classify]\ngrace_period = \"5s\"\n" +
		"[cleanup.runaway]\nrss_mib = 64\nopen_files = 32\ncpu_percent = 50.0\n[monitor]\nfd_cap = 1000\n")
	before := stateSnapshot(t, sd)

	r := e.run("status", "--json", "--state-dir", sd, "--policy", pol)
	if r.code != 0 {
		t.Fatalf("status --json: %d %s", r.code, r.stderr)
	}
	v := agentView(t, parseStatus(t, r.stdout))
	if v.Avail != "ok" {
		t.Fatalf("agent view %s: %s", v.Avail, v.Reason)
	}
	if v.RunawaysMode != "report" {
		t.Errorf("runaways_mode = %q, want report", v.RunawaysMode)
	}
	// files and alloc are idle orphans: F02 plans them as orphans, so they are
	// not runaway candidates. hog is busy (activity is its only blocker): a
	// runaway candidate. attached has a live parent.
	checks := []struct {
		name      string
		pid       int
		flag      string
		threshold string
		candidate bool
	}{
		{"files", files.PID, "open_files", "open files ≥ 32", false},
		{"alloc", alloc.PID, "rss", "rss ≥ 64 MiB", false},
		{"hog", hog.PID, "rss", "rss ≥ 64 MiB", true},
		{"attached", attached.PID, "rss", "rss ≥ 64 MiB", false},
	}
	for _, c := range checks {
		en := v.entry(t, c.pid)
		if !has(en.Flags, c.flag) || !has(en.Exceeded, c.threshold) {
			t.Errorf("%s: flags %v exceeded %v, want %s (%s)", c.name, en.Flags, en.Exceeded, c.flag, c.threshold)
		}
		want := "agent-reaper plan --runaway " + itoa(c.pid)
		switch {
		case c.candidate && (en.Candidate != "runaway_candidate" || en.Suggestion != want):
			t.Errorf("%s: candidate %q suggestion %q, want %q", c.name, en.Candidate, en.Suggestion, want)
		case c.candidate && (en.ModePermits == nil || *en.ModePermits):
			t.Errorf("%s: mode_permits %v, want false in the default report mode", c.name, en.ModePermits)
		case !c.candidate && (en.Candidate == "runaway_candidate" || strings.Contains(en.Suggestion, "agent-reaper plan")):
			t.Errorf("%s: not a candidate, got %q / %q", c.name, en.Candidate, en.Suggestion)
		case !c.candidate && en.Reason == "":
			t.Errorf("%s: missing the not-a-candidate reason", c.name)
		}
	}
	for _, f := range []*testfixture.Fixture{files, alloc} {
		if en := v.entry(t, f.PID); !strings.Contains(en.Reason, "orphans category") {
			t.Errorf("idle orphan %d: reason %q", f.PID, en.Reason)
		}
	}
	if en := v.entry(t, hog.PID); !has(en.Flags, "high_cpu") || !has(en.Exceeded, "cpu ≥ 50%") {
		t.Errorf("hog: flags %v exceeded %v, want high_cpu too", en.Flags, en.Exceeded)
	}
	if en := v.entry(t, hog.PID); has(en.Flags, "persistent_high_cpu") {
		t.Error("hog: persistent_high_cpu without recorded history")
	}

	text := e.run("status", "--state-dir", sd, "--policy", pol)
	if text.code != 0 {
		t.Fatalf("status: %d %s", text.code, text.stderr)
	}
	for _, c := range checks {
		cmd := "agent-reaper plan --runaway " + itoa(c.pid)
		if c.candidate != strings.Contains(text.stdout, cmd) {
			t.Errorf("%s: text suggestion presence %v, want %v\n%s", c.name, !c.candidate, c.candidate, text.stdout)
		}
	}
	if !strings.Contains(text.stdout, "runaways category is in report mode") {
		t.Errorf("text lacks the runaways mode note:\n%s", text.stdout)
	}
	if !strings.Contains(text.stdout, "re-checks") {
		t.Errorf("text lacks the plan re-check note:\n%s", text.stdout)
	}

	if after := stateSnapshot(t, sd); len(after) != len(before) {
		t.Errorf("status changed the state directory: %v -> %v", before, after)
	}
	wt := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	wj := e.run("watch", "--json", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	for i, w := range []result{wt, wj} {
		if w.code != 0 {
			t.Fatalf("watch %d: %d %s", i, w.code, w.stderr)
		}
	}
	for _, p := range []string{"plans", "audit.jsonl"} {
		if _, err := os.Lstat(filepath.Join(sd, p)); !os.IsNotExist(err) {
			t.Errorf("%s exists after status/watch", p)
		}
	}
	assertNoSignals(t, map[string]string{"files": lg("files"), "alloc": lg("alloc"), "hog": lg("hog")})
	for i, out := range []result{r, text, wt, wj} {
		if strings.Contains(out.stdout+out.stderr, secret) || strings.Contains(out.stdout, "--token") {
			t.Errorf("output %d leaked the planted secret or argv", i)
		}
	}
	_ = filepath.WalkDir(filepath.Join(sd, "samples"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			if bytes.Contains(b, []byte(secret)) || bytes.Contains(b, []byte("--token")) {
				t.Errorf("history %s contains the planted secret or argv", p)
			}
		}
		return nil
	})
	for _, f := range []*testfixture.Fixture{files, alloc, hog, attached} {
		if !alive(t, f) {
			t.Errorf("fixture %d is gone after status/watch", f.PID)
		}
	}
}
