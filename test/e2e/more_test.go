package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

func itoa(i int) string { return strconv.Itoa(i) }

func alive(t *testing.T, f *testfixture.Fixture) bool {
	t.Helper()
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := s.Processes[f.PID]
	return p != nil && p.StartTime.Equal(f.Start) && p.State != proc.StateZombie
}

func testSleep() { time.Sleep(50 * time.Millisecond) }

func TestExplain(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	claude := testfixture.CopyAs(t, dir, "claude") // deterministic agent session parent
	orphan := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	_, attached := testfixture.ParentWithChild(t, claude, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")

	r := e.run("explain", itoa(attached.PID))
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	for _, want := range []string{"Ancestry:", "Verdict: PROTECTED", "live-session-child", "Evidence:"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("explain output missing %q:\n%s", want, r.stdout)
		}
	}
	r = e.run("explain", itoa(orphan.PID), "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var d struct {
		SchemaVersion int              `json:"schema_version"`
		Process       map[string]any   `json:"process"`
		Ancestry      []map[string]any `json:"ancestry"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
		t.Fatal(err)
	}
	if d.SchemaVersion != 1 || d.Process["reason"] == "" || len(d.Process["evidence"].([]any)) == 0 {
		t.Errorf("explain json incomplete: %+v", d)
	}

	// Gone process: exit 3.
	gone := testfixture.Start(t, fx, testfixture.CleanEnv(), "sleep", "--ttl", "60s")
	gone.Stop(t)
	waitGone(t, gone)
	if r := e.run("explain", itoa(gone.PID)); r.code != 3 || !strings.Contains(r.stderr, "not found") {
		t.Errorf("gone pid: exit %d %q", r.code, r.stderr)
	}
	for _, bad := range [][]string{{"explain"}, {"explain", "abc"}, {"explain", "-5"}, {"explain", "1", "2"}} {
		if r := e.run(bad...); r.code != 2 {
			t.Errorf("%v: exit %d", bad, r.code)
		}
	}
}

func waitGone(t *testing.T, f *testfixture.Fixture) {
	for i := 0; i < 100; i++ {
		if !alive(t, f) {
			return
		}
		testSleep()
	}
	t.Fatal("fixture did not exit")
}

func TestPolicyScenarios(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	tmux := testfixture.CopyAs(t, dir, "tmux")
	orphan := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	mux := testfixture.Orphan(t, tmux, testfixture.CleanEnv(), "sleep")

	pol := e.writePolicy(`version = 1
[classify]
grace_period = "5s"
[[protect]]
name = "keep-fixture"
executable = "fixture"
reason = "test protection"
[[override]]
name = "lab-only"
unprotect_class = "multiplexer"
reason = "e2e test"
`)
	r := e.run("scan", "--json", "--all", "--policy", pol)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	d := validateScan(t, r.stdout)
	p := find(d, orphan.PID)
	if p == nil || p["verdict"] != "protected" || p["protection"].(map[string]any)["rule"] != "keep-fixture" {
		t.Errorf("operator rule not applied: %v", p)
	}
	if len(d.Policy.Overrides) != 1 || d.Policy.Source != pol {
		t.Errorf("override/policy source missing: %+v", d.Policy)
	}
	if v := verdictOf(t, d, mux.PID); v == "protected" {
		t.Errorf("multiplexer override not applied: %s", v)
	}
	table := e.run("scan", "--policy", pol)
	if !strings.Contains(table.stdout, "WARNING: built-in protections disabled") || !strings.Contains(table.stdout, "lab-only") {
		t.Errorf("override banner missing:\n%s", table.stdout)
	}
	ex := e.run("explain", itoa(orphan.PID), "--policy", pol)
	if !strings.Contains(ex.stdout, "keep-fixture") || !strings.Contains(ex.stdout, "WARNING") {
		t.Errorf("explain must show rule and banner:\n%s", ex.stdout)
	}

	// Malformed and missing explicit policies fail closed with exit 4 and no verdicts.
	bad := e.writePolicy("version = 1\nunknown_setting = true\n")
	for _, args := range [][]string{
		{"scan", "--policy", bad},
		{"scan", "--policy", filepath.Join(e.home, "does-not-exist.toml")},
		{"explain", itoa(orphan.PID), "--policy", bad},
	} {
		r := e.run(args...)
		if r.code != 4 || r.stdout != "" {
			t.Errorf("%v: exit %d stdout %q", args, r.code, r.stdout)
		}
	}
	// Default location is honoured.
	cfg := filepath.Join(e.home, "cfg", "agent-reaper")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "policy.toml"), []byte("version = = 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("scan"); r.code != 4 {
		t.Errorf("default policy location ignored: exit %d", r.code)
	}
}

func TestDoctor(t *testing.T) {
	e := newEnv(t)
	before := tree(t, e.home)
	r := e.run("doctor")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	for _, want := range []string{"process-table", "own-process-details", "activity-sampling", "service-manager", "privacy-protected-folders", "policy-file", "config-dir", "state-dir", "helper:ps", "platform"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("doctor missing %s:\n%s", want, r.stdout)
		}
	}
	j := e.run("doctor", "--json")
	var d struct {
		Capabilities []struct{ Name, Status, Reason string } `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(j.stdout), &d); err != nil || len(d.Capabilities) < 8 {
		t.Fatalf("doctor json: %v %s", err, j.stdout)
	}
	for _, c := range d.Capabilities {
		if c.Status != "available" && c.Status != "partial" && c.Status != "unavailable" {
			t.Errorf("bad status %+v", c)
		}
		if c.Reason == "" {
			t.Errorf("empty reason %+v", c)
		}
	}
	if after := tree(t, e.home); after != before {
		t.Errorf("doctor wrote files:\n%s", after)
	}
	// Invalid policy: full report still printed, exit 4 (contract).
	bad := e.writePolicy("version = = 1")
	for _, args := range [][]string{{"doctor", "--policy", bad}, {"doctor", "--json", "--policy", bad}} {
		r := e.run(args...)
		if r.code != 4 || !strings.Contains(r.stdout, "policy-file") {
			t.Errorf("%v: exit %d, report present=%v", args, r.code, strings.Contains(r.stdout, "policy-file"))
		}
	}
}
