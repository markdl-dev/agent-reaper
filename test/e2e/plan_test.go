package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// stateDir is a private, task-owned state directory outside HOME.
func stateDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func cleanupPolicy(modes string) string {
	return "version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[classify]\ngrace_period = \"5s\"\n" +
		"[cleanup]\nstability_window = \"1s\"\nstability_samples = 2\n" + modes
}

func pidList(fs ...*testfixture.Fixture) string {
	var s []string
	for _, f := range fs {
		s = append(s, strconv.Itoa(f.PID))
	}
	return strings.Join(s, ",")
}

type planDoc struct {
	Schema string `json:"schema"`
	Plan   *struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
		Trees  []struct {
			Root     int    `json:"root"`
			Category string `json:"category"`
			Runaway  bool   `json:"runaway"`
			Members  []struct {
				Identity struct {
					PID int `json:"pid"`
				} `json:"identity"`
			} `json:"members"`
		} `json:"trees"`
	} `json:"plan"`
	ReportOnly []candidateDoc `json:"report_only"`
	Excluded   []candidateDoc `json:"excluded"`
	Runaway    []struct {
		PID      int  `json:"pid"`
		Selected bool `json:"selected"`
	} `json:"runaway_candidates"`
	ApplyCommand string `json:"apply_command"`
	ApplyNote    string `json:"apply_note"`
}

type candidateDoc struct {
	PID     int    `json:"pid"`
	Verdict string `json:"verdict"`
	Reason  string `json:"reason"`
}

func parsePlan(t *testing.T, out string) planDoc {
	t.Helper()
	var d planDoc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("plan JSON: %v\n%s", err, out)
	}
	if d.Schema != "agent-reaper/plan-result/v1" {
		t.Fatalf("schema %q", d.Schema)
	}
	return d
}

func (d planDoc) memberPIDs() []int {
	var out []int
	if d.Plan == nil {
		return out
	}
	for _, tr := range d.Plan.Trees {
		for _, m := range tr.Members {
			out = append(out, m.Identity.PID)
		}
	}
	sort.Ints(out)
	return out
}

func (d planDoc) excludedReason(pid int) (string, bool) {
	for _, c := range d.Excluded {
		if c.PID == pid {
			return c.Verdict + ": " + c.Reason, true
		}
	}
	return "", false
}

// stateSnapshot captures names, modes and content hashes under dir.
func stateSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		fi, _ := d.Info()
		rel, _ := filepath.Rel(dir, p)
		v := fi.Mode().String()
		if fi.Mode().IsRegular() {
			b, _ := os.ReadFile(p)
			s := sha256.Sum256(b)
			v += " " + hex.EncodeToString(s[:])
		}
		out[rel] = v
		return nil
	})
	return out
}

func assertNoSignals(t *testing.T, logs map[string]string) {
	t.Helper()
	for name, path := range logs {
		if got := testfixture.SignalLog(t, path); len(got) != 0 {
			t.Errorf("fixture %s received signals %v", name, got)
		}
	}
}

// T020 — AP-2 preview: only the genuine orphan tree is planned; decoys are
// excluded with reasons; no fixture receives any signal; the state dir gains
// only the plan, the ledger, its anchor and the lock.
func TestPlanOnlyOrphansDecoysExcluded(t *testing.T) {
	if !darwin() {
		t.Skip("orphan-candidate fixtures are verified on macOS (F01 Linux collector is partial)")
	}
	e := newEnv(t)
	dir, fx := fixtures(t)
	hermes := testfixture.CopyAs(t, dir, "hermes")
	tmux := testfixture.CopyAs(t, dir, "tmux")
	logs := t.TempDir()
	lg := func(n string) string { return filepath.Join(logs, n+".log") }
	marker := testfixture.CleanEnv("CLAUDECODE=1")

	orphan := testfixture.OrphanWith(t, fx, marker, "log-signals", []string{"--siglog=" + lg("orphan")})
	_, attached := testfixture.Parent(t, fx, marker, "sleep")                // live-parent worker
	daemon := testfixture.Orphan(t, hermes, testfixture.CleanEnv(), "sleep") // terminal-less harness daemon
	text := testfixture.OrphanWith(t, fx, testfixture.CleanEnv(), "log-signals", []string{"--siglog=" + lg("text")}, "claude", "mcp", "stream-json")
	mux := testfixture.Orphan(t, tmux, testfixture.CleanEnv(), "sleep")
	waitPastGrace(5 * time.Second)

	sd := stateDir(t)
	homeBefore := tree(t, e.home)
	pol := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"plan\"\n"))
	r := e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan, attached, daemon, text, mux))
	if r.code != 0 {
		t.Fatalf("plan exit %d: %s", r.code, r.stderr)
	}
	d := parsePlan(t, r.stdout)
	if got := d.memberPIDs(); len(got) != 1 || got[0] != orphan.PID {
		t.Fatalf("planned members %v, want only orphan %d; excluded=%+v", got, orphan.PID, d.Excluded)
	}
	for name, f := range map[string]*testfixture.Fixture{"attached": attached, "daemon": daemon, "text": text, "tmux": mux} {
		if why, ok := d.excludedReason(f.PID); !ok || len(why) < 5 {
			t.Errorf("decoy %s (%d) not excluded with a reason: %q", name, f.PID, why)
		}
	}
	if d.ApplyCommand != "" || !strings.Contains(d.ApplyNote, "apply mode") {
		t.Errorf("plan-mode preview must not offer apply and must say why: %q / %q", d.ApplyCommand, d.ApplyNote)
	}
	time.Sleep(300 * time.Millisecond)
	assertNoSignals(t, map[string]string{"orphan": lg("orphan"), "text": lg("text")})
	for _, f := range []*testfixture.Fixture{orphan, attached, daemon, text, mux} {
		if !f.Alive() {
			t.Errorf("fixture %d died during plan", f.PID)
		}
	}
	if after := tree(t, e.home); after != homeBefore {
		t.Errorf("plan wrote outside the state dir:\nbefore:\n%s\nafter:\n%s", homeBefore, after)
	}
	snap := stateSnapshot(t, sd)
	want := map[string]bool{".": true, "plans": true, "plans/" + d.Plan.ID + ".json": true, "audit.jsonl": true, "audit.head": true, "lock": true}
	for k := range snap {
		if !want[k] {
			t.Errorf("unexpected state entry %q", k)
		}
	}
	for k := range want {
		if _, ok := snap[k]; !ok {
			t.Errorf("missing state entry %q", k)
		}
	}
	if !strings.HasPrefix(snap["plans/"+d.Plan.ID+".json"], "-rw-------") || !strings.HasPrefix(snap["audit.jsonl"], "-rw-------") {
		t.Errorf("state files not private: %v", snap)
	}
}

// T021 — plan list / plan show / audit leave the state dir byte-identical; a
// tampered plan file is shown as invalid.
func TestPlanListShowReadOnly(t *testing.T) {
	if !darwin() {
		t.Skip("orphan-candidate fixtures are verified on macOS")
	}
	e := newEnv(t)
	_, fx := fixtures(t)
	orphan := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"plan\"\n"))
	d := parsePlan(t, e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan)).stdout)
	if d.Plan == nil {
		t.Fatal("no plan")
	}
	before := stateSnapshot(t, sd)
	for _, args := range [][]string{{"plan", "list"}, {"plan", "list", "--json"}, {"plan", "show", d.Plan.ID}, {"plan", "show", d.Plan.ID, "--json"}, {"audit"}, {"audit", "--json"}} {
		r := e.run(append(args, "--state-dir", sd)...)
		if r.code != 0 {
			t.Fatalf("%v: exit %d %s", args, r.code, r.stderr)
		}
		if args[0] == "plan" && args[1] == "list" && !strings.Contains(r.stdout, "pending") {
			t.Errorf("plan list: %s", r.stdout)
		}
	}
	if after := stateSnapshot(t, sd); !equalMaps(before, after) {
		t.Fatalf("read-only commands changed the state dir:\n%v\n%v", before, after)
	}
	planFile := filepath.Join(sd, "plans", d.Plan.ID+".json")
	b, _ := os.ReadFile(planFile)
	if err := os.WriteFile(planFile, []byte(strings.Replace(string(b), `"v":1`, `"v":1 `, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.run("plan", "list", "--state-dir", sd)
	if !strings.Contains(r.stdout, "invalid") {
		t.Errorf("tampered plan not shown as invalid:\n%s", r.stdout)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// T022 — default policy saves nothing and signals nothing (SC-009); off is
// not evaluated; invalid modes are policy errors.
func TestPlanDefaultPolicyReportOnly(t *testing.T) {
	e := newEnv(t)
	_, fx := fixtures(t)
	logs := t.TempDir()
	log := filepath.Join(logs, "o.log")
	orphan := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "log-signals", []string{"--siglog=" + log})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	def := e.writePolicy(cleanupPolicy(""))
	r := e.run("plan", "--json", "--policy", def, "--state-dir", sd, "--only", pidList(orphan))
	if r.code != 0 {
		t.Fatalf("plan exit %d: %s", r.code, r.stderr)
	}
	d := parsePlan(t, r.stdout)
	if d.Plan != nil {
		t.Fatal("default policy saved a plan")
	}
	if darwin() && (len(d.ReportOnly) != 1 || d.ReportOnly[0].PID != orphan.PID) {
		t.Errorf("report-only = %+v", d.ReportOnly)
	}
	if entries, _ := os.ReadDir(filepath.Join(sd, "plans")); len(entries) != 0 {
		t.Errorf("plan files written: %v", entries)
	}
	off := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"off\"\n"))
	d = parsePlan(t, e.run("plan", "--json", "--policy", off, "--state-dir", sd, "--only", pidList(orphan)).stdout)
	if d.Plan != nil {
		t.Error("off category planned")
	}
	for _, c := range d.ReportOnly {
		if c.PID == orphan.PID {
			t.Errorf("off category evaluated as report-only: %+v", c)
		}
	}
	if why, ok := d.excludedReason(orphan.PID); darwin() && (!ok || !strings.Contains(why, "is off")) {
		t.Errorf("explicitly listed off-category pid must be explained as off: %q", why)
	}
	if darwin() && verdictOf(t, validateScan(t, e.run("scan", "--json", "--all", "--policy", off).stdout), orphan.PID) == "absent" {
		t.Error("off category must stay visible in scan")
	}
	bad := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"auto\"\n"))
	if r := e.run("plan", "--policy", bad, "--state-dir", sd); r.code != 4 {
		t.Errorf("invalid mode exit %d", r.code)
	}
	assertNoSignals(t, map[string]string{"orphan": log})
}

// T029 — a runaway is listed but planned only when named.
func TestPlanRunawayRequiresSelection(t *testing.T) {
	if !darwin() {
		t.Skip("orphan-candidate fixtures are verified on macOS")
	}
	e := newEnv(t)
	_, fx := fixtures(t)
	hogf := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "hog", []string{"--rss-mib=160", "--spin"})
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(cleanupPolicy("[cleanup.runaway]\nrss_mib = 64\n[cleanup.category.orphans]\nmode = \"plan\"\n[cleanup.category.runaways]\nmode = \"plan\"\n"))
	d := parsePlan(t, e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(hogf)).stdout)
	if d.Plan != nil {
		t.Fatalf("runaway planned without --runaway: %v", d.memberPIDs())
	}
	listed := false
	for _, rc := range d.Runaway {
		listed = listed || (rc.PID == hogf.PID && !rc.Selected)
	}
	if !listed {
		t.Fatalf("hog not listed as runaway candidate: %+v / excluded %+v", d.Runaway, d.Excluded)
	}
	// Always restrict e2e plans to fixture pids (--only), even with --runaway.
	d = parsePlan(t, e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(hogf), "--runaway", pidList(hogf)).stdout)
	if got := d.memberPIDs(); len(got) != 1 || got[0] != hogf.PID {
		t.Fatalf("plan must contain only the fixture: %v; excluded %+v; runaway %+v", got, d.Excluded, d.Runaway)
	}
	if d.Plan == nil || len(d.Plan.Trees) != 1 || !d.Plan.Trees[0].Runaway || d.Plan.Trees[0].Root != hogf.PID {
		t.Fatalf("selected runaway not planned: %+v / excluded %+v", d.Plan, d.Excluded)
	}
	if !hogf.Alive() {
		t.Fatal("planning signalled the runaway fixture")
	}
}
