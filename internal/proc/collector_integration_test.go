package proc_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

func TestCollectorSeesFixture(t *testing.T) {
	exe := testfixture.Binary(t)
	env := testfixture.CleanEnv("CLAUDECODE=1", "MY_API_TOKEN=supersecretvalue123")
	f := testfixture.Start(t, exe, env, "sleep", "--ttl", "60s", "--", "--token=hunter2hunter2", "claude", "mcp")

	snap, err := proc.NewCollector().Collect(context.Background(), proc.Options{SampleWindow: 300 * time.Millisecond, Home: os.Getenv("HOME")})
	if err != nil {
		t.Fatal(err)
	}
	p := snap.Processes[f.PID]
	if p == nil {
		t.Fatalf("fixture %d not in snapshot", f.PID)
	}
	if !p.StartTime.Equal(f.Start) || p.UID != os.Getuid() {
		t.Fatalf("identity mismatch: %+v vs %+v", p.Identity, f)
	}
	if !p.DetailsReadable {
		t.Fatalf("details unreadable: %s", p.ReadError)
	}
	if !p.HasEnvKey("CLAUDECODE") || !p.HasEnvKey("MY_API_TOKEN") {
		t.Fatalf("env keys missing: %v", p.EnvKeys)
	}
	joined := strings.Join(p.Argv, " ")
	if strings.Contains(joined, "hunter2hunter2") {
		t.Fatalf("argv not redacted: %q", joined)
	}
	if !strings.Contains(joined, "--token=[REDACTED]") || !strings.HasSuffix(joined, " mcp") {
		t.Fatalf("structural argv unexpected: %q", joined)
	}
	if len(p.IdentityArgv) == 0 || fmt.Sprint(p.IdentityArgv) != "[sensitive]" {
		t.Fatal("raw argv must be held for recognition and never format")
	}
	if p.HasTTY {
		t.Fatal("fixture should have no controlling terminal")
	}
	if snap.SamplingAvailable && p.CPUPercent == nil {
		t.Fatal("sampling available but no CPU value")
	}
	if p.LaunchedUnder != "" {
		t.Fatalf("XPC_SERVICE_NAME=0 must not be recorded, got %q", p.LaunchedUnder)
	}
}

func TestCollectorDropsExitedProcess(t *testing.T) {
	exe := testfixture.Binary(t)
	f := testfixture.Start(t, exe, testfixture.CleanEnv(), "sleep", "--ttl", "60s")
	f.Stop(t)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
		if err != nil {
			t.Fatal(err)
		}
		p := snap.Processes[f.PID]
		if p == nil || !p.StartTime.Equal(f.Start) || p.State == proc.StateZombie {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("exited fixture still reported as live")
}

func TestOrphanFixtureIsReparented(t *testing.T) {
	exe := testfixture.Binary(t)
	o := testfixture.Orphan(t, exe, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	snap, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := snap.Processes[o.PID]
	if p == nil {
		t.Fatal("orphan missing")
	}
	if p.PPID == os.Getpid() {
		t.Fatal("orphan still attached to test process")
	}
}

// Pass 3: the allowlisted XPC_SERVICE_NAME value is process-controlled and is
// redacted before it is stored.
func TestCollectorRedactsIdentifierValue(t *testing.T) {
	exe := testfixture.Binary(t)
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + os.Getenv("HOME"), "XPC_SERVICE_NAME=com.example.sk-proj-ABCDEFGHIJKLMNOPQRSTUV123"}
	f := testfixture.Start(t, exe, env, "sleep", "--ttl", "60s")
	snap, err := proc.NewCollector().Collect(context.Background(), proc.Options{Home: os.Getenv("HOME")})
	if err != nil {
		t.Fatal(err)
	}
	p := snap.Processes[f.PID]
	if p == nil {
		t.Fatal("fixture missing")
	}
	if strings.Contains(p.LaunchedUnder, "sk-proj-ABCDEFGHIJKLMNOPQRSTUV123") || p.LaunchedUnder == "" {
		t.Fatalf("LaunchedUnder not redacted: %q", p.LaunchedUnder)
	}
}
