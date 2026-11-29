package doctor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/execute"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/state"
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

// Pass-11 finding: a transient ledger snapshot while a writer holds the lock
// is a write in progress, not damage.
func TestDoctorTransientLedgerInProgress(t *testing.T) {
	pr, dir := stateProbes(t)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	l := audit.New(sd)
	lg, _ := l.Read()
	exp := time.Now().Add(time.Hour)
	for i := 0; i < 3; i++ {
		if err := l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: fmt.Sprintf("20261129T12000%dZ-0123456789abcdef", i), Digest: strings.Repeat("a", 64), Kind: audit.KindCleanup, Expires: &exp}); err != nil {
			t.Fatal(err)
		}
	}
	// Anchor two records behind (what an anchor-first read sees mid-append).
	raw, _ := os.ReadFile(filepath.Join(dir, "audit.jsonl"))
	first := strings.SplitN(string(raw), "\n", 2)[0]
	sum := sha256.Sum256([]byte(first))
	if err := os.WriteFile(filepath.Join(dir, "audit.head"), []byte(`{"v":1,"seq":1,"hash":"`+hex.EncodeToString(sum[:])+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lock, err := sd.Lock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	caps := Run(context.Background(), pr)
	if c := capByName(caps, "audit-ledger"); c == nil || c.Status != Partial || !strings.Contains(c.Reason, "in progress") {
		t.Fatalf("audit-ledger = %+v", c)
	}
}

type okWatcher struct{}

func (okWatcher) Add(int) error                               { return nil }
func (okWatcher) Pending() ([]execute.Event, error)           { return nil, nil }
func (okWatcher) Wait(time.Duration) ([]execute.Event, error) { return nil, nil }
func (okWatcher) Close() error                                { return nil }

// T057 / FR-042, FR-045, FR-047: apply capability and the residual race note.
func TestDoctorApplyCapabilities(t *testing.T) {
	pr, _ := stateProbes(t)
	pr.NewWatcher = func() (execute.Watcher, error) { return okWatcher{}, nil }
	caps := Run(context.Background(), pr)
	if c := capByName(caps, "apply"); c == nil || c.Status != Available || strings.Contains(c.Reason, "never forced") ||
		!strings.Contains(c.Reason, "SIGKILL) only for separately authorized escalation plans") {
		t.Fatalf("apply = %+v", c)
	}
	if c := capByName(caps, "identity-check"); c == nil || c.Status != Partial || !strings.Contains(c.Reason, "process-identity.md") {
		t.Fatalf("identity-check = %+v", c)
	}
	pr.NewWatcher = func() (execute.Watcher, error) { return nil, execute.ErrUnsupported }
	caps = Run(context.Background(), pr)
	if c := capByName(caps, "apply"); c == nil || c.Status != Unavailable || !strings.Contains(c.Reason, "unavailable") {
		t.Fatalf("unsupported apply = %+v", c)
	}
}
