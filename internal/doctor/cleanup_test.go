package doctor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/paths"
)

func capByName(caps []Capability, name string) *Capability {
	for i := range caps {
		if caps[i].Name == name {
			return &caps[i]
		}
	}
	return nil
}

func stateProbes(t *testing.T) (Probes, string) {
	pr := probes(t, "linux")
	xdg := t.TempDir()
	pr.Paths = paths.Env{GOOS: "linux", Getenv: func(k string) string {
		return map[string]string{"HOME": xdg, "XDG_STATE_HOME": xdg}[k]
	}}
	return pr, filepath.Join(xdg, "agent-reaper")
}

func TestDoctorCleanupStateMissing(t *testing.T) {
	pr, dir := stateProbes(t)
	caps := Run(context.Background(), pr)
	if c := capByName(caps, "cleanup-state"); c == nil || c.Status != Available || !strings.Contains(c.Reason, "not created") {
		t.Fatalf("cleanup-state = %+v", c)
	}
	if c := capByName(caps, "durable-storage"); c == nil || c.Status != Available {
		t.Fatalf("durable-storage = %+v", c)
	}
	if _, err := os.Lstat(dir); err == nil {
		t.Fatal("doctor created the state directory")
	}
}

func TestDoctorCleanupStateChecks(t *testing.T) {
	pr, dir := stateProbes(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	caps := Run(context.Background(), pr)
	for _, n := range []string{"cleanup-state", "state-lock", "audit-ledger"} {
		if c := capByName(caps, n); c == nil || c.Status != Available {
			t.Errorf("%s = %+v", n, c)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "audit.jsonl"), []byte("{bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	caps = Run(context.Background(), pr)
	if c := capByName(caps, "audit-ledger"); c == nil || c.Status != Unavailable || !strings.Contains(c.Reason, "damaged") {
		t.Errorf("damaged ledger = %+v", c)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	if string(before) != string(after) {
		t.Fatal("doctor modified the ledger")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("doctor created files: %v", entries)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	caps = Run(context.Background(), pr)
	if c := capByName(caps, "cleanup-state"); c == nil || c.Status != Unavailable || !strings.Contains(c.Reason, "refuse") {
		t.Errorf("open state dir = %+v", c)
	}
}

// Pass-6 finding: a missing explicit --state-dir is unavailable (never created).
func TestDoctorExplicitMissingStateDir(t *testing.T) {
	pr, _ := stateProbes(t)
	pr.StateDir = filepath.Join(t.TempDir(), "missing")
	caps := Run(context.Background(), pr)
	if c := capByName(caps, "cleanup-state"); c == nil || c.Status != Unavailable || !strings.Contains(c.Reason, "never created") {
		t.Fatalf("cleanup-state = %+v", c)
	}
	// Pass-7 finding: the top-level state-dir capability agrees.
	if c := capByName(caps, "state-dir"); c == nil || c.Status != Unavailable {
		t.Fatalf("state-dir = %+v", c)
	}
}
