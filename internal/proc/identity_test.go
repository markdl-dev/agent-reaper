package proc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

func TestReadIdentityMatchesSnapshot(t *testing.T) {
	f := testfixture.Start(t, testfixture.Binary(t), testfixture.CleanEnv(), "sleep", "--ttl", "60s")
	id, err := proc.ReadIdentity(f.PID)
	if err != nil {
		t.Fatal(err)
	}
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := s.Processes[f.PID]
	if p == nil || !id.StartTime.Equal(p.StartTime) || id.UID != p.UID || id.Exe != p.Executable || id.PPID != p.PPID || id.Comm != p.Comm {
		t.Fatalf("identity %+v vs snapshot %+v", id, p)
	}
	table, err := proc.ReadTableLite()
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := table[f.PID]; !ok || !e.StartTime.Equal(id.StartTime) || e.PPID != id.PPID {
		t.Fatalf("table entry %+v", e)
	}
}

func TestReadIdentityExecInPlace(t *testing.T) {
	dir := t.TempDir()
	a := testfixture.CopyAs(t, dir, "fixture-a")
	b := testfixture.CopyAs(t, dir, "fixture-b")
	trig := filepath.Join(dir, "go")
	f := testfixture.Start(t, a, testfixture.CleanEnv(), "exec-on", "--trigger", trig, "--exec-as", b, "--ttl", "60s")
	before, err := proc.ReadIdentity(f.PID)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(trig, nil, 0o600)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		after, err := proc.ReadIdentity(f.PID)
		if err == nil && strings.HasSuffix(after.Exe, "fixture-b") {
			if !after.StartTime.Equal(before.StartTime) || after.PID != before.PID {
				t.Fatalf("exec changed pid/start: %+v vs %+v", after, before)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("exec-in-place not observed")
}

func TestReadIdentityGone(t *testing.T) {
	// A pid far beyond PID_MAX cannot exist.
	if _, err := proc.ReadIdentity(99999999); !errors.Is(err, proc.ErrGone) {
		t.Fatalf("err = %v, want ErrGone", err)
	}
}
