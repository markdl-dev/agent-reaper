package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Review pass 3: --listen and --allow-host are validated before the default
// policy path is resolved, so their exit codes do not depend on HOME.
func TestServeValidatesFlagsBeforePolicyLookup(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"serve", "--listen", "0.0.0.0:0"}, ExitRefused},
		{[]string{"serve", "--listen", "localhost:0"}, ExitRefused},
		{[]string{"serve", "--listen", "127.0.0.1"}, ExitUsage},
		{[]string{"serve", "--allow-host", "*.ts.net"}, ExitUsage},
	} {
		if code, _, se := run(c.args...); code != c.code {
			t.Errorf("%v: exit %d, want %d (%s)", c.args, code, c.code, se)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// Review pass 3: when the URL and token path cannot be printed, serve stops
// (listener closed) and exits 1 instead of serving unseen.
func TestServeStopsWhenStartupOutputFails(t *testing.T) {
	sd := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(sd, 0o700); err != nil {
		t.Fatal(err)
	}
	pol := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(pol, []byte("version = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- Main([]string{"serve", "--listen", "127.0.0.1:0", "--state-dir", sd, "--policy", pol}, failWriter{}, &discard{})
	}()
	select {
	case code := <-done:
		if code != ExitRuntime {
			t.Fatalf("exit %d, want %d", code, ExitRuntime)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve kept running although its start-up output failed")
	}
}

type discard struct{}

func (*discard) Write(p []byte) (int, error) { return len(p), nil }
