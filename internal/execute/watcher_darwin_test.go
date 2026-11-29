//go:build darwin

package execute

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

func waitFor(t *testing.T, w Watcher, pid int, kind EventKind) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		evs, err := w.Wait(200 * time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.PID == pid && e.Kind == kind {
				return
			}
		}
	}
	t.Fatalf("no %s event for %d", kind, pid)
}

func TestWatcherExecAndExit(t *testing.T) {
	dir := t.TempDir()
	a := testfixture.CopyAs(t, dir, "fixture-a")
	b := testfixture.CopyAs(t, dir, "fixture-b")
	trig := filepath.Join(dir, "go")
	f := testfixture.Start(t, a, testfixture.CleanEnv(), "exec-on", "--trigger", trig, "--exec-as", b, "--ttl", "3s")
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Add(f.PID); err != nil {
		t.Fatal(err)
	}
	if evs, _ := w.Pending(); len(evs) != 0 {
		t.Fatalf("unexpected events %v", evs)
	}
	_ = os.WriteFile(trig, nil, 0o600)
	waitFor(t, w, f.PID, EventExec)
	waitFor(t, w, f.PID, EventExit) // ttl expires
}

func TestWatcherFork(t *testing.T) {
	trig := filepath.Join(t.TempDir(), "go")
	f := testfixture.Start(t, testfixture.Binary(t), testfixture.CleanEnv(), "fork-on", "--trigger", trig, "--ttl", "30s")
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Add(f.PID); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(trig, nil, 0o600)
	waitFor(t, w, f.PID, EventFork)
}

func TestWatcherGone(t *testing.T) {
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Add(99999999); err != ErrGone {
		t.Fatalf("err = %v, want ErrGone", err)
	}
}

// Pass-2 finding: every queued event is returned, even beyond one buffer.
func TestWatcherDrainsAllBatches(t *testing.T) {
	orig := keventBatch
	t.Cleanup(func() { keventBatch = orig })
	keventBatch = 1
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	var fs []*testfixture.Fixture
	for i := 0; i < 3; i++ {
		f := testfixture.Start(t, testfixture.Binary(t), testfixture.CleanEnv(), "sleep", "--ttl", "1s")
		if err := w.Add(f.PID); err != nil {
			t.Fatal(err)
		}
		fs = append(fs, f)
	}
	time.Sleep(2500 * time.Millisecond) // all three exit
	evs, err := w.Pending()
	if err != nil {
		t.Fatal(err)
	}
	exits := map[int]bool{}
	for _, e := range evs {
		if e.Kind == EventExit {
			exits[e.PID] = true
		}
	}
	for _, f := range fs {
		if !exits[f.PID] {
			t.Fatalf("exit of %d not drained (events %v)", f.PID, evs)
		}
	}
}
