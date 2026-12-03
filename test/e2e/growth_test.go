package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
)

func writeRandomFile(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, n)
	rand.Read(b)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// allocated is a file's allocated size (st_blocks × 512).
func allocated(t *testing.T, p string) int64 {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return blocksOf(fi) * 512
}

// seedGrowth writes recorded growth lines in the history format, as watch
// would have (a test helper; the state directory is disposable).
func seedGrowth(t *testing.T, sd string, recs ...monitor.GrowthRecord) {
	t.Helper()
	st, err := history.OpenForWrite(sd)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.Append(history.SeriesGrowth, r.Time, b); err != nil {
			t.Fatal(err)
		}
	}
}

// growthLines returns every recorded growth line.
func growthLines(t *testing.T, sd string) []string {
	t.Helper()
	dir := filepath.Join(sd, "samples")
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "g-") {
			continue
		}
		fi, _ := e.Info()
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o", e.Name(), fi.Mode().Perm())
		}
		b, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			out = append(out, sc.Text())
		}
	}
	return out
}

type growthDoc struct {
	Growth []struct {
		Label string `json:"label"`
		Total struct {
			Size        valueDoc `json:"size"`
			Delta       valueDoc `json:"delta"`
			BaselineAge float64  `json:"baseline_age"`
		} `json:"total"`
	} `json:"growth"`
	States map[string]map[string]any `json:"states"`
}

// T049 / SC-006: a fixture grown past its alert size relative to a 25 h
// baseline is reported as warning, with the delta within ±1% of the known
// allocated growth; symlinked content is excluded.
func TestGrowthFixture(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	root := filepath.Join(t.TempDir(), "target")
	writeRandomFile(t, filepath.Join(root, "base", "f"), 1<<20)
	outside := t.TempDir()
	writeRandomFile(t, filepath.Join(outside, "big"), 16<<20)
	if err := os.Symlink(outside, filepath.Join(root, "link-out")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	base := monitor.MeasureGrowth(ctx, root, "")
	if base.Status != "" {
		t.Fatalf("baseline measurement: %+v", base)
	}
	def := monitor.GrowthDef(root, "")
	seedGrowth(t, sd, monitor.GrowthRecord{V: 1, Type: "growth", Time: time.Now().UTC().Add(-25 * time.Hour), Label: "fx", Def: def, Size: &base.Size, Duration: 0.01})
	var grown int64
	for i := 0; i < 6; i++ {
		p := filepath.Join(root, "new", fmt.Sprintf("g%d", i))
		writeRandomFile(t, p, 1<<20)
		grown += allocated(t, p)
	}
	grown += allocated(t, filepath.Join(root, "new"))
	pol := e.writePolicy(fmt.Sprintf("version = 1\n[[monitor.growth]]\nlabel = \"fx\"\npath = %q\nalert_gib = 0.004\n", root))
	// Two samples: the measurement runs beside sampling and is recorded with
	// the next recorded sample.
	if r := e.run("watch", "--count", "2", "--interval", "10s", "--state-dir", sd, "--policy", pol); r.code != 0 {
		t.Fatalf("watch: %d %s", r.code, r.stderr)
	}
	lines := growthLines(t, sd)
	if len(lines) != 2 {
		t.Fatalf("growth lines = %q", lines)
	}
	if strings.Contains(strings.Join(lines, "\n"), root) {
		t.Fatal("growth history contains the target path")
	}
	r := e.run("status", "--json", "--state-dir", sd, "--policy", pol)
	if r.code != 0 {
		t.Fatalf("status: %d %s", r.code, r.stderr)
	}
	var d growthDoc
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Growth) != 1 || d.Growth[0].Label != "fx" || d.Growth[0].Total.Delta.Avail != "ok" {
		t.Fatalf("growth = %+v", d.Growth)
	}
	delta := int64(d.Growth[0].Total.Delta.Value.(float64))
	if diff := delta - grown; diff < -grown/100 || diff > grown/100 {
		t.Fatalf("delta %d not within ±1%% of the known allocated growth %d", delta, grown)
	}
	if age := d.Growth[0].Total.BaselineAge; age < 25*3600 || age > 25*3600+300 {
		t.Fatalf("baseline age = %f", age)
	}
	if st := d.States["growth:fx"]["state"]; st != "warning" {
		t.Fatalf("growth:fx state = %v", st)
	}
	r = e.run("status", "--state-dir", sd, "--policy", pol)
	if !strings.Contains(r.stdout, "GROWTH    fx  ") || !strings.Contains(r.stdout, " in 25h") {
		t.Fatalf("status text:\n%s", r.stdout)
	}
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.HasPrefix(l, "GROWTH") && !strings.HasSuffix(strings.TrimSpace(l), "warning") {
			t.Fatalf("growth line not warning: %q", l)
		}
	}
	// status reads; it never walks (the history is unchanged by it).
	if got := growthLines(t, sd); len(got) != 2 {
		t.Fatalf("status changed growth history: %q", got)
	}
}

// T049: a slow target does not delay samples beyond the interval.
func TestWatchGrowthConcurrent(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	root := filepath.Join(t.TempDir(), "deep")
	for i := 0; i < 60; i++ {
		p := root
		for j := 0; j < 50; j++ {
			p = filepath.Join(p, fmt.Sprintf("d%d", (i+j)%7))
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pol := e.writePolicy(fmt.Sprintf("version = 1\n[monitor]\ngrowth_timeout = \"1s\"\n[[monitor.growth]]\nlabel = \"slow\"\npath = %q\npattern = \"*\"\n", root))
	start := time.Now()
	cmd := exec.Command(binary, "watch", "--json", "--count", "2", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	cmd.Env = e.vars()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if el := time.Since(start); el > 25*time.Second {
		t.Fatalf("two samples at a 10s interval took %s", el)
	}
	var times []time.Time
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var d struct {
			Sample struct {
				Time time.Time `json:"time"`
			} `json:"sample"`
		}
		if err := json.Unmarshal([]byte(l), &d); err != nil {
			t.Fatal(err)
		}
		times = append(times, d.Sample.Time)
	}
	if len(times) != 2 {
		t.Fatalf("samples = %d", len(times))
	}
	if gap := times[1].Sub(times[0]); gap > 11*time.Second {
		t.Fatalf("second sample %s after the first (interval 10s)", gap)
	}
	lines := growthLines(t, sd)
	if len(lines) == 0 {
		t.Fatal("the slow target was never recorded (measured or timed out)")
	}
}

// T049 / SC-008, FR-044: a planted secret-shaped label and subdirectory name
// and terminal escapes are redacted and sanitized in output and history.
func TestGrowthRedaction(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	const secret = "ghp_" + "Zx9Kq2LmN8pR4sT6vW1yB3dF5hJ7kM0nQ2rS"
	root := filepath.Join(t.TempDir(), "target")
	writeRandomFile(t, filepath.Join(root, "cache-"+secret, "f"), 1<<20)
	writeRandomFile(t, filepath.Join(root, "esc\x1b[31mred", "f"), 1<<20)
	pol := e.writePolicy(fmt.Sprintf("version = 1\n[[monitor.growth]]\nlabel = %q\npath = %q\npattern = \"*\"\n", secret, root))
	outs := []result{
		e.run("watch", "--count", "2", "--interval", "10s", "--state-dir", sd, "--policy", pol),
		e.run("watch", "--json", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol),
		e.run("status", "--state-dir", sd, "--policy", pol),
		e.run("status", "--json", "--state-dir", sd, "--policy", pol),
		e.run("doctor", "--state-dir", sd, "--policy", pol),
	}
	for i, r := range outs {
		if r.code != 0 {
			t.Fatalf("run %d: %d %s", i, r.code, r.stderr)
		}
		all := r.stdout + r.stderr
		if strings.Contains(all, secret) || strings.Contains(all, "\x1b") {
			t.Fatalf("run %d leaked the planted secret or an escape:\n%q", i, all)
		}
	}
	lines := growthLines(t, sd)
	if len(lines) < 3 {
		t.Fatalf("growth lines = %q", lines)
	}
	joined := strings.Join(lines, "\n")
	if strings.Contains(joined, secret) || strings.Contains(joined, "\x1b") || strings.Contains(joined, `\u001b`) {
		t.Fatalf("growth history not redacted/sanitized:\n%s", joined)
	}
	if !strings.Contains(outs[3].stdout, `\\x1b[31mred`) {
		t.Fatalf("the escaped subdirectory name is not shown in its sanitized form:\n%s", outs[3].stdout)
	}
}
