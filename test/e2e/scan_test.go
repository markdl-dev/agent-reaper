package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

const secret = "SUPERSECRETTOKENVALUE0123456789abcdef"

func TestScanFixtureSuite(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	tmux := testfixture.CopyAs(t, dir, "tmux")
	hermes := testfixture.CopyAs(t, dir, "hermes")

	marker := testfixture.CleanEnv("CLAUDECODE=1", "OPENAI_API_KEY="+secret)
	orphan := testfixture.Orphan(t, fx, marker, "sleep", "--token="+secret, "Bearer "+secret)
	treeRoot := testfixture.Orphan(t, fx, marker, "tree")
	hot := testfixture.Orphan(t, fx, marker, "busy")
	decoy := testfixture.Orphan(t, fx, testfixture.CleanEnv(), "sleep", "claude", "mcp", "stream-json", "--session-id", "x")
	_, attached := testfixture.Parent(t, fx, marker, "sleep")
	mux := testfixture.Orphan(t, tmux, testfixture.CleanEnv(), "sleep")
	testfixture.Start(t, hermes, testfixture.CleanEnv(), "sleep", "--ttl", "120s")
	supervised := testfixture.Orphan(t, fx, testfixture.CleanEnv("HERMES_SPAWN=1"), "sleep")

	before := tree(t, e.home)

	// Young: default-ish grace keeps the genuine orphan in use.
	young := e.writePolicy("version = 1\n[classify]\ngrace_period = \"1h\"\n")
	r := e.run("scan", "--json", "--all", "--policy", young)
	if r.code != 0 {
		t.Fatalf("scan exit %d: %s", r.code, r.stderr)
	}
	d := validateScan(t, r.stdout)
	if v := verdictOf(t, d, orphan.PID); v == "orphan-candidate" {
		t.Errorf("young orphan must not be a candidate, got %s", v)
	}

	grace := 5 * time.Second
	waitPastGrace(grace)
	pol := e.writePolicy("version = 1\n[classify]\ngrace_period = \"5s\"\n")
	r = e.run("scan", "--json", "--all", "--policy", pol)
	if r.code != 0 {
		t.Fatalf("scan exit %d: %s", r.code, r.stderr)
	}
	d = validateScan(t, r.stdout)

	if darwin() {
		if v := verdictOf(t, d, orphan.PID); v != "orphan-candidate" {
			t.Errorf("genuine orphan: %s (%v)", v, find(d, orphan.PID)["reason"])
		}
		if v := verdictOf(t, d, treeRoot.PID); v != "orphan-candidate" {
			t.Errorf("orphan tree root: %s (%v)", v, find(d, treeRoot.PID)["reason"])
		}
		treeChild := 0
		for _, p := range d.Processes {
			if tr, ok := p["tree_root"].(float64); ok && int(tr) == treeRoot.PID {
				treeChild++
			}
		}
		if treeChild != 1 {
			t.Errorf("expected 1 tree member under %d, got %d", treeRoot.PID, treeChild)
		}
	} else {
		for _, pid := range []int{orphan.PID, treeRoot.PID} {
			if v := verdictOf(t, d, pid); v == "orphan-candidate" {
				t.Errorf("linux must not produce orphan candidates (pid %d)", pid)
			}
		}
	}
	decoys := map[string]int{"busy": hot.PID, "decoy": decoy.PID, "attached": attached.PID, "tmux": mux.PID, "supervised": supervised.PID}
	for name, pid := range decoys {
		if v := verdictOf(t, d, pid); v == "orphan-candidate" {
			t.Errorf("%s decoy %d became an orphan candidate", name, pid)
		}
	}
	if v := verdictOf(t, d, decoy.PID); v != "not-agent" {
		t.Errorf("text decoy: %s", v)
	}
	if v := verdictOf(t, d, mux.PID); v != "protected" {
		t.Errorf("multiplexer: %s", v)
	}
	if v := verdictOf(t, d, supervised.PID); darwin() && v != "protected" {
		t.Errorf("supervised child: %s (%v)", v, find(d, supervised.PID)["reason"])
	}
	if v := verdictOf(t, d, hot.PID); darwin() && v != "in-use" {
		t.Errorf("busy orphan: %s", v)
	}

	// Table output and secret checks across formats.
	table := e.run("scan", "--all", "--policy", pol)
	explain := e.run("explain", itoa(orphan.PID), "--policy", pol)
	explainJSON := e.run("explain", itoa(orphan.PID), "--json", "--policy", pol)
	for name, out := range map[string]string{"json": r.stdout, "table": table.stdout, "explain": explain.stdout, "explain-json": explainJSON.stdout} {
		if strings.Contains(out, secret) {
			t.Errorf("secret leaked in %s output", name)
		}
	}
	if !strings.Contains(table.stdout, "read-only") {
		t.Error("table footer missing")
	}

	// No side effects: fixtures still alive with the same identity, no files written.
	for name, f := range map[string]*testfixture.Fixture{"orphan": orphan, "tree": treeRoot, "busy": hot, "decoy": decoy, "attached": attached, "tmux": mux, "supervised": supervised} {
		if !alive(t, f) {
			t.Errorf("fixture %s (%d) was disturbed", name, f.PID)
		}
	}
	after := tree(t, e.home)
	if before != after {
		t.Errorf("filesystem changed under HOME:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestScanFiltersAndUsage(t *testing.T) {
	e := newEnv(t)
	r := e.run("scan", "--verdict", "orphan-candidate", "--json", "--sample", "0s")
	if r.code != 0 {
		t.Fatalf("exit %d %s", r.code, r.stderr)
	}
	d := validateScan(t, r.stdout)
	for _, p := range d.Processes {
		if p["verdict"] != "orphan-candidate" {
			t.Fatalf("filter leaked %v", p["verdict"])
		}
	}
	for _, args := range [][]string{{"scan", "--verdict", "nope"}, {"scan", "--sample", "20s"}, {"scan", "extra"}, {"bogus"}, {"scan", "--unknown"}} {
		if r := e.run(args...); r.code != 2 {
			t.Errorf("%v: exit %d, want 2", args, r.code)
		}
	}
	if r := e.run("version"); r.code != 0 || !strings.Contains(r.stdout, "agent-reaper") {
		t.Errorf("version: %d %q", r.code, r.stdout)
	}
}
