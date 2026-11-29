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

type statusDoc struct {
	V        int    `json:"v"`
	Overall  string `json:"overall"`
	Recorded bool   `json:"recorded"`
	History  struct {
		Available bool   `json:"available"`
		Records   int    `json:"records"`
		Reason    string `json:"reason"`
	} `json:"history"`
	Sample   map[string]json.RawMessage `json:"sample"`
	States   map[string]map[string]any  `json:"states"`
	Settings struct {
		NonDefault []string `json:"non_default"`
	} `json:"settings"`
}

type valueDoc struct {
	Value  any    `json:"value"`
	Avail  string `json:"availability"`
	Reason string `json:"reason"`
}

func parseStatus(t *testing.T, out string) statusDoc {
	t.Helper()
	var d statusDoc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("status JSON: %v\n%s", err, out)
	}
	if d.V != 1 {
		t.Fatalf("schema v = %d", d.V)
	}
	return d
}

// metricValues flattens the sample's Value objects ("memory.available", ...).
func metricValues(t *testing.T, d statusDoc) map[string]valueDoc {
	t.Helper()
	out := map[string]valueDoc{}
	for group, raw := range d.Sample {
		var m map[string]valueDoc
		if json.Unmarshal(raw, &m) == nil {
			for k, v := range m {
				if v.Avail != "" {
					out[group+"."+k] = v
				}
			}
		}
		var v valueDoc
		if json.Unmarshal(raw, &v) == nil && v.Avail != "" {
			out[group] = v
		}
	}
	return out
}

// T019 / SC-002 — status and doctor write nothing anywhere, take no lock and
// signal nothing.
func TestStatusReadOnly(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	// Pre-populate history with one watch sample.
	pol := e.writePolicy("version = 1\n")
	if r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol); r.code != 0 {
		t.Fatalf("seed watch: %d %s", r.code, r.stderr)
	}
	os.Remove(filepath.Join(sd, "lock"))
	sentinel := t.TempDir()
	os.WriteFile(filepath.Join(sentinel, "keep"), []byte("x"), 0o600)
	logs := t.TempDir()
	_, fx := fixtures(t)
	f := testfixture.Start(t, fx, testfixture.CleanEnv(), "log-signals", "--siglog="+filepath.Join(logs, "f.log"))
	defer f.Stop(t)

	beforeState, beforeHome, beforeSentinel := stateSnapshot(t, sd), tree(t, e.home), tree(t, sentinel)
	for _, args := range [][]string{
		{"status", "--state-dir", sd, "--policy", pol},
		{"status", "--json", "--state-dir", sd, "--policy", pol},
		{"doctor", "--state-dir", sd, "--policy", pol},
		{"status", "--policy", pol}, // default state location: must not be created
	} {
		if r := e.run(args...); r.code != 0 {
			t.Fatalf("%v: exit %d %s", args, r.code, r.stderr)
		}
	}
	if !equalMaps(beforeState, stateSnapshot(t, sd)) {
		t.Fatalf("state directory changed:\nbefore %v\nafter  %v", beforeState, stateSnapshot(t, sd))
	}
	if _, err := os.Lstat(filepath.Join(sd, "lock")); !os.IsNotExist(err) {
		t.Fatal("status or doctor created the lock file")
	}
	if tree(t, e.home) != beforeHome || tree(t, sentinel) != beforeSentinel {
		t.Fatal("status or doctor changed files outside the state directory")
	}
	if !f.Alive() {
		t.Fatal("fixture died")
	}
	assertNoSignals(t, map[string]string{"f": filepath.Join(logs, "f.log")})
}

// T019 / SC-001 — a real read-only render within 5 s; core metrics present.
func TestStatusLiveRender(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n")
	start := time.Now()
	r := e.run("status", "--json", "--state-dir", sd, "--policy", pol)
	elapsed := time.Since(start)
	if r.code != 0 {
		t.Fatalf("status: %d %s", r.code, r.stderr)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("status took %s (> 5 s)", elapsed)
	}
	d := parseStatus(t, r.stdout)
	vals := metricValues(t, d)
	// SC-001: every metric doctor reports available has a real value.
	dr := e.run("doctor", "--json", "--state-dir", sd, "--policy", pol)
	var doc struct {
		Capabilities []struct{ Name, Status, Reason string } `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(dr.stdout), &doc); err != nil {
		t.Fatalf("doctor JSON: %v", err)
	}
	notAvail := map[string]bool{}
	for _, c := range doc.Capabilities {
		if name, ok := strings.CutPrefix(c.Name, "monitor-metric:"); ok && c.Status != "available" {
			notAvail[name] = true
		}
	}
	want := []string{"load.m1", "load.m5", "load.m15", "cpu_use", "memory.physical", "memory.available", "memory.available_share",
		"memory.pressure", "memory.compressed", "memory.wired", "memory.wired_share", "swap.total", "swap.used", "swap.swapouts",
		"open_files.used", "open_files.limit", "open_files.share"}
	checked := 0
	for _, k := range want {
		if notAvail[k] {
			continue
		}
		checked++
		if v, ok := vals[k]; !ok || v.Avail != "ok" {
			t.Errorf("%s = %+v, but doctor reports it available", k, v)
		}
	}
	if darwin() && checked != len(want) {
		t.Errorf("doctor reports %d metrics unavailable on darwin: %v", len(want)-checked, notAvail)
	}
	for k, v := range vals {
		if v.Avail != "ok" && v.Reason == "" {
			t.Errorf("%s is %s without a reason", k, v.Avail)
		}
	}
	if d.Recorded || d.History.Available {
		t.Fatalf("recorded=%v history=%+v on an empty state dir", d.Recorded, d.History)
	}
	if ents, _ := os.ReadDir(sd); len(ents) != 0 {
		t.Fatalf("state directory not empty: %v", ents)
	}
}

// T019 — JSON shape and non-default settings (FR-040, FR-043).
func TestStatusJSON(t *testing.T) {
	e := newEnv(t)
	pol := e.writePolicy("version = 1\n[monitor]\ncooldown = \"30m\"\n[monitor.thresholds]\nfs_free_warning = 0.2\n")
	r := e.run("status", "--json", "--policy", pol)
	if r.code != 0 {
		t.Fatalf("status: %d %s", r.code, r.stderr)
	}
	d := parseStatus(t, r.stdout)
	nd := strings.Join(d.Settings.NonDefault, ",")
	if !strings.Contains(nd, "cooldown=30m0s") || !strings.Contains(nd, "fs_free_warning=0.2") {
		t.Fatalf("non-default settings = %q", nd)
	}
	if _, ok := d.States["fs.free:~"]; !ok {
		t.Fatalf("states lack fs.free:~: %v", d.States)
	}
	for k, v := range metricValues(t, d) {
		if f, ok := v.Value.(float64); ok && strings.HasSuffix(k, "share") && (f < 0 || f > 1) {
			t.Errorf("%s = %v is not a ratio", k, f)
		}
	}
	text := e.run("status", "--policy", pol)
	if text.code != 0 || !strings.Contains(text.stdout, "status never records") || !strings.Contains(text.stdout, "cooldown=30m0s") {
		t.Fatalf("text status:\n%s", text.stdout)
	}
}

func TestMonitorUsageErrors(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{
		{"status", "extra"},
		{"status", "--interval", "10s"},
		{"watch", "--interval", "5s"},
		{"watch", "--count", "0"},
		{"scan", "--count", "2"},
	} {
		if r := e.run(args...); r.code != 2 {
			t.Errorf("%v: exit %d, want 2", args, r.code)
		}
	}
	pol := e.writePolicy("version = 1\n[monitor]\nbogus = 1\n")
	if r := e.run("status", "--policy", pol); r.code != 4 {
		t.Errorf("unknown monitor key: exit %d, want 4", r.code)
	}
}

// Review pass 10: doctor probes monitoring with the effective policy, so a
// configured filesystem that cannot be measured is reported.
func TestDoctorUsesMonitorPolicy(t *testing.T) {
	e := newEnv(t)
	missing := filepath.Join(t.TempDir(), "gone")
	pol := e.writePolicy("version = 1\n[[monitor.filesystem]]\npath = \"" + missing + "\"\n")
	r := e.run("doctor", "--json", "--policy", pol)
	var doc struct {
		Capabilities []struct{ Name, Status, Reason string } `json:"capabilities"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, r.stdout)
	}
	found := false
	for _, c := range doc.Capabilities {
		if strings.HasPrefix(c.Name, "monitor-metric:filesystem:") && strings.Contains(c.Name, "gone") && c.Status == "unavailable" {
			found = true
		}
	}
	if !found {
		t.Fatalf("configured filesystem not probed: %+v", doc.Capabilities)
	}
}
