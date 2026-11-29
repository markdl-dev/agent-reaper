package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// T026 — the ledger names who acted; damage makes audit and plan exit 7; a
// deleted ledger leaves earlier plans invalid; planted secrets never appear in
// plans, audit records or output (SC-008).
func TestAuditIntegrityAndRedaction(t *testing.T) {
	if !darwin() {
		t.Skip("orphan-candidate fixtures are verified on macOS")
	}
	e := newEnv(t)
	_, fx := fixtures(t)
	env := testfixture.CleanEnv("CLAUDECODE=1", "OPENAI_API_KEY="+secret)
	orphan := testfixture.Orphan(t, fx, env, "sleep", "--token="+secret, "Bearer "+secret, "--api-key", secret)
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"plan\"\n"))
	r := e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan))
	if r.code != 0 {
		t.Fatalf("plan: %d %s", r.code, r.stderr)
	}
	d := parsePlan(t, r.stdout)
	if d.Plan == nil {
		t.Fatalf("no plan: %+v", d.Excluded)
	}
	text := e.run("plan", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan))
	a := e.run("audit", "--state-dir", sd)
	aj := e.run("audit", "--json", "--state-dir", sd)
	show := e.run("plan", "show", d.Plan.ID, "--json", "--state-dir", sd)
	if a.code != 0 || !strings.Contains(a.stdout, "plan-created") {
		t.Fatalf("audit: %d\n%s", a.code, a.stdout)
	}
	if !strings.Contains(aj.stdout, `"uid"`) {
		t.Errorf("audit records must name the user: %s", aj.stdout)
	}
	var files []string
	_ = filepath.Walk(sd, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			files = append(files, string(b))
		}
		return nil
	})
	for i, s := range append([]string{r.stdout, r.stderr, text.stdout, a.stdout, aj.stdout, show.stdout}, files...) {
		if strings.Contains(s, secret) {
			t.Errorf("planted secret leaked in output/file #%d", i)
		}
	}

	ledger := filepath.Join(sd, "audit.jsonl")
	b, _ := os.ReadFile(ledger)
	flipped := []byte(strings.Replace(string(b), `"plan-created"`, `"plan-createe"`, 1))
	if err := os.WriteFile(ledger, flipped, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("audit", "--state-dir", sd); r.code != 7 || !strings.Contains(r.stdout, "ledger: line") {
		t.Errorf("damaged ledger: audit exit %d\n%s", r.code, r.stdout)
	}
	if r := e.run("plan", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan)); r.code != 7 {
		t.Errorf("damaged ledger: plan exit %d", r.code)
	}
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	l := e.run("plan", "list", "--state-dir", sd)
	if !strings.Contains(l.stdout, d.Plan.ID) || !strings.Contains(l.stdout, "invalid") {
		t.Errorf("plan from a deleted ledger must be invalid:\n%s", l.stdout)
	}
}
