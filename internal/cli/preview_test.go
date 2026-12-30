package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
)

func previewSources(t *testing.T, now time.Time) {
	old := newSources
	t.Cleanup(func() { newSources = old })
	newSources = func() monitor.Sources {
		return monitor.Sources{
			GOOS: "linux", Now: func() time.Time { return now }, CPUs: func() int { return 1 },
			ReadFile: func(path string) ([]byte, error) {
				if path == "/proc/sys/kernel/random/boot_id" {
					return []byte("fixture"), nil
				}
				return nil, os.ErrPermission
			},
			Sleep: func(context.Context, time.Duration) error { return nil },
			Statfs: func(string) (monitor.FSInfo, error) {
				return monitor.FSInfo{Total: 100, Free: 3, Avail: 3, Dev: 1}, nil
			},
		}
	}
}

func TestDiskPreview(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	previewSources(t, time.Now())
	for _, args := range [][]string{{"disk-preview"}, {"disk-preview", "--json"}} {
		var b bytes.Buffer
		if Main(args, &b, &b) != 0 || !bytes.Contains(b.Bytes(), []byte("critical")) ||
			!bytes.Contains(b.Bytes(), []byte("operator")) ||
			!bytes.Contains(bytes.ToLower(b.Bytes()), []byte("provisional")) ||
			bytes.Contains(b.Bytes(), []byte("sustained")) || bytes.Contains(b.Bytes(), []byte(root)) ||
			len(args) > 1 && !json.Valid(b.Bytes()) {
			t.Fatal(b.String())
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
