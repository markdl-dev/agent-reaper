package testfixture

import (
	"context"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

func live(t *testing.T, f *Fixture) bool {
	t.Helper()
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	p := s.Processes[f.PID]
	return p != nil && p.StartTime.Equal(f.Start) && p.State != proc.StateZombie
}

// A fixture whose recorded identity no longer matches (simulated pid reuse)
// must not cause any signal to the live process or its descendants.
func TestStopTreeRefusesMismatchedRoot(t *testing.T) {
	exe := Binary(t)
	par, child := Parent(t, exe, CleanEnv(), "sleep")
	stale := &Fixture{PID: par.PID, Start: par.Start.Add(-time.Hour)}
	stale.StopTree(t)
	time.Sleep(200 * time.Millisecond)
	if !live(t, par) || !live(t, child) {
		t.Fatal("StopTree signalled a process whose identity did not match")
	}
	par.StopTree(t)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (live(t, par) || live(t, child)) {
		time.Sleep(50 * time.Millisecond)
	}
	if live(t, par) || live(t, child) {
		t.Fatal("matching StopTree did not stop the fixture tree")
	}
}
