// Package e2e drives the real agent-reaper binary against disposable,
// task-owned fixture processes. It never touches real workloads.
package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

var binary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "agent-reaper-e2e-")
	if err != nil {
		panic(err)
	}
	binary = filepath.Join(dir, "agent-reaper")
	cmd := exec.Command("go", "build", "-o", binary, "github.com/markdl-dev/agent-reaper/cmd/agent-reaper")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		panic(string(out))
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// env is an isolated environment: HOME and XDG dirs point into a temp dir.
type env struct {
	t         *testing.T
	home      string
	policyDir string // outside HOME so side-effect checks see only the binary's writes
}

func newEnv(t *testing.T) *env {
	return &env{t: t, home: t.TempDir(), policyDir: t.TempDir()}
}

func (e *env) vars() []string {
	return []string{
		"HOME=" + e.home,
		"PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + filepath.Join(e.home, "cfg"),
		"XDG_STATE_HOME=" + filepath.Join(e.home, "state"),
	}
}

type result struct {
	code   int
	stdout string
	stderr string
}

func (e *env) run(args ...string) result {
	e.t.Helper()
	cmd := exec.Command(binary, args...)
	cmd.Env = e.vars()
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		e.t.Fatal(err)
	}
	return result{code, so.String(), se.String()}
}

func (e *env) writePolicy(src string) string {
	e.t.Helper()
	p := filepath.Join(e.policyDir, "policy.toml")
	if err := os.WriteFile(p, []byte(src), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return p
}

// tree lists every path under root with size and mode, for side-effect checks.
func tree(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		lines = append(lines, p+" "+fi.Mode().String()+" "+fi.ModTime().Format(time.RFC3339Nano))
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

type scanDoc struct {
	SchemaVersion int    `json:"schema_version"`
	GeneratedAt   string `json:"generated_at"`
	HostPlatform  string `json:"host_platform"`
	Policy        struct {
		Source    string           `json:"source"`
		Overrides []map[string]any `json:"overrides"`
	} `json:"policy"`
	Processes []map[string]any `json:"processes"`
	Summary   map[string]int   `json:"summary"`
}

var (
	requiredProcFields = []string{"pid", "start_time", "uid", "executable", "ppid", "harness", "role", "lineage", "activity", "verdict", "reason", "evidence", "missing"}
	verdicts           = map[string]bool{"protected": true, "in-use": true, "orphan-candidate": true, "unknown": true, "not-agent": true}
)

// validateScan checks the document against contracts/scan-output.schema.json.
func validateScan(t *testing.T, out string) scanDoc {
	t.Helper()
	var d scanDoc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if d.SchemaVersion != 1 || d.GeneratedAt == "" || d.HostPlatform == "" || d.Policy.Source == "" || d.Summary == nil || d.Policy.Overrides == nil {
		t.Fatalf("missing top-level fields: %+v", d)
	}
	if _, err := time.Parse(time.RFC3339, d.GeneratedAt); err != nil {
		t.Fatalf("generated_at: %v", err)
	}
	for _, p := range d.Processes {
		for _, f := range requiredProcFields {
			if _, ok := p[f]; !ok {
				t.Fatalf("process missing %q: %v", f, p)
			}
		}
		if !verdicts[p["verdict"].(string)] {
			t.Fatalf("bad verdict %v", p["verdict"])
		}
		for _, k := range []string{"evidence", "missing"} {
			for _, ev := range p[k].([]any) {
				m := ev.(map[string]any)
				for _, f := range []string{"code", "fact", "source", "effect"} {
					if _, ok := m[f]; !ok {
						t.Fatalf("evidence missing %q", f)
					}
				}
			}
		}
	}
	return d
}

func find(d scanDoc, pid int) map[string]any {
	for _, p := range d.Processes {
		if int(p["pid"].(float64)) == pid {
			return p
		}
	}
	return nil
}

func verdictOf(t *testing.T, d scanDoc, pid int) string {
	t.Helper()
	p := find(d, pid)
	if p == nil {
		return "absent"
	}
	return p["verdict"].(string)
}

// fixtures copies the fixture binary under recognisable names.
func fixtures(t *testing.T) (dir string, fixture string) {
	dir = t.TempDir()
	return dir, testfixture.CopyAs(t, dir, "fixture")
}

func darwin() bool { return runtime.GOOS == "darwin" }

// waitPastGrace sleeps until fixtures started now are older than grace.
func waitPastGrace(grace time.Duration) { time.Sleep(grace + time.Second) }
