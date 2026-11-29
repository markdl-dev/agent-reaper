//go:build darwin

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// T064 (US5): a survivor of a graceful stop is forcibly terminated only
// through a separately created and authorized escalation plan; a decoy is
// never touched; escalation is refused when not permitted or when the source
// has no completed apply.
func TestEscalateSurvivor(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	logs := t.TempDir()
	survivor := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "ignore-term", []string{"--siglog=" + filepath.Join(logs, "s.log")})
	decoy := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "log-signals", []string{"--siglog=" + filepath.Join(logs, "d.log")})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	escalating := "[cleanup.category.orphans]\nmode = \"apply\"\nescalation = true\n"
	pol := e.writePolicy(applyPolicyFor(escalating, "2s"))

	// Escalating a plan that was never applied is refused.
	pending, _ := planFor(t, e, pol, sd, "--only", pidList(survivor))
	if r := e.run("plan", "--escalate", pending, "--policy", pol, "--state-dir", sd); r.code != 5 || !strings.Contains(r.stdout, "no completed apply") {
		t.Fatalf("escalate pending plan: %d %s", r.code, r.stdout)
	}

	id, digest := planFor(t, e, pol, sd, "--only", pidList(survivor))
	mustBeFixtureOnlyPlan(t, sd, id, fixtureTree(t, survivor))
	r := e.run("apply", id, "--digest", digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 || parseApply(t, r.stdout).outcome(survivor.PID) != "survived" {
		t.Fatalf("graceful apply: %d %s", r.code, r.stdout)
	}

	// Not permitted by policy: refused.
	noEsc := filepath.Join(t.TempDir(), "noesc.toml")
	writeFile(t, noEsc, applyPolicyFor("[cleanup.category.orphans]\nmode = \"apply\"\n", "2s"))
	if r := e.run("plan", "--escalate", id, "--policy", noEsc, "--state-dir", sd); r.code != 5 || !strings.Contains(r.stdout, "not permitted") {
		t.Fatalf("escalate without permission: %d %s", r.code, r.stdout)
	}

	r = e.run("plan", "--escalate", id, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 {
		t.Fatalf("escalate: %d %s", r.code, r.stderr)
	}
	var esc struct {
		Plan *struct {
			ID     string `json:"id"`
			Digest string `json:"digest"`
			Kind   string `json:"kind"`
		} `json:"plan"`
		ApplyCommand string `json:"apply_command"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &esc); err != nil || esc.Plan == nil || esc.Plan.Kind != "escalation" || esc.Plan.ID == id {
		t.Fatalf("escalation plan: %v\n%s", err, r.stdout)
	}
	mustBeFixtureOnlyPlan(t, sd, esc.Plan.ID, fixtureTree(t, survivor))
	if !survivor.Alive() {
		t.Fatal("creating an escalation plan must not signal anything")
	}
	r = e.run("apply", esc.Plan.ID, "--digest", esc.Plan.Digest, "--json", "--policy", pol, "--state-dir", sd)
	if r.code != 0 || parseApply(t, r.stdout).outcome(survivor.PID) != "done" {
		t.Fatalf("escalation apply: %d %s", r.code, r.stdout)
	}
	if !waitExited(survivor, 3*time.Second) {
		t.Fatal("survivor still running after forced termination")
	}
	if !decoy.Alive() || len(testfixture.SignalLog(t, filepath.Join(logs, "d.log"))) != 0 {
		t.Fatal("decoy was signalled")
	}
	// An escalation plan cannot itself be escalated, and is single-use.
	if r := e.run("plan", "--escalate", esc.Plan.ID, "--policy", pol, "--state-dir", sd); r.code != 5 || !strings.Contains(r.stdout, "cannot itself be escalated") {
		t.Fatalf("escalate an escalation: %d %s", r.code, r.stdout)
	}
	if r := e.run("apply", esc.Plan.ID, "--digest", esc.Plan.Digest, "--policy", pol, "--state-dir", sd); r.code != 5 {
		t.Fatalf("second escalation apply: %d", r.code)
	}
	a := e.run("audit", "--plan", esc.Plan.ID, "--json", "--state-dir", sd)
	if !strings.Contains(a.stdout, `"escalation-created"`) || !strings.Contains(a.stdout, `"signal": "KILL"`) {
		t.Fatalf("audit of the escalation:\n%s", a.stdout)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
