package state

import (
	"bufio"
	"os"
	"os/exec"
	"testing"
	"time"
)

// TestHelperLockHolder is not a test: when re-executed with the env var set it
// holds the state lock until killed.
func TestHelperLockHolder(t *testing.T) {
	dir := os.Getenv("AGENT_REAPER_TEST_LOCK_HOLDER")
	if dir == "" {
		t.Skip("helper process only")
	}
	sd, err := Open(dir, false)
	if err != nil {
		os.Exit(3)
	}
	if _, err := sd.Lock(); err != nil {
		os.Exit(4)
	}
	os.Stdout.WriteString("locked\n")
	time.Sleep(time.Minute)
	os.Exit(0)
}

// FR-022: the kernel releases the lock when its holder dies; it is never
// broken by inference.
func TestLockReleasedWhenHolderDies(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperLockHolder$")
	cmd.Env = append(os.Environ(), "AGENT_REAPER_TEST_LOCK_HOLDER="+sd.Path)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || line != "locked\n" {
		t.Fatalf("helper did not lock: %q %v", line, err)
	}
	if _, err := sd.Lock(); err != ErrBusy {
		t.Fatalf("lock held by helper: %v, want ErrBusy", err)
	}
	if held, _ := sd.LockHeld(); !held {
		t.Fatal("LockHeld must see the helper's lock")
	}
	_ = cmd.Process.Kill() // our own child process
	_ = cmd.Wait()
	l, err := sd.Lock()
	if err != nil {
		t.Fatalf("lock not released after holder died: %v", err)
	}
	_ = l.Release()
}
