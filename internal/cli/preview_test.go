package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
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
	previewSources(t, time.Now())
	for _, args := range [][]string{{"disk-preview"}, {"disk-preview", "--json"}} {
		var b bytes.Buffer
		if Main(args, &b, &b) != 0 || !bytes.Contains(b.Bytes(), []byte("critical")) ||
			!bytes.Contains(b.Bytes(), []byte("operator")) || bytes.Contains(b.Bytes(), []byte(root)) ||
			len(args) > 1 && !json.Valid(b.Bytes()) {
			t.Fatal(b.String())
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}

func TestDiskPreviewPersistenceBoundary(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	now := time.Now().UTC().Truncate(time.Second)
	previewSources(t, now)
	file := filepath.Join(root, "policy.toml")
	if err := os.WriteFile(file, []byte("version = 1\n[monitor]\npersistence = \"1h\"\nmax_gap = \"20m\"\ninterval = \"15m\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := policy.Load(file, true)
	if err != nil {
		t.Fatal(err)
	}
	d, err := state.Open(filepath.Join(root, "state"), true)
	if err != nil {
		t.Fatal(err)
	}
	rec := monitor.Recorder{Dir: d, Params: monitor.Params(p), Interval: p.Monitor.Interval, Retention: p.Monitor.Retention, Cap: p.Monitor.HistoryCap, Window: monitor.HistoryWindow(p)}
	for _, age := range []int{70, 55, 40, 25, 10} {
		src := newSources()
		src.Now = func() time.Time { return now.Add(-time.Duration(age) * time.Minute) }
		c := monitor.HostCollector{Src: src, Budget: p.Monitor.SampleBudget, Filesystems: monitor.FSTargets(p, root)}
		res := rec.Record(c.Collect(context.Background()), func(s monitor.Sample, h monitor.HistoryView) monitor.View {
			return monitor.Evaluate(p, s, h, rec.Interval)
		})
		if !res.Recorded {
			t.Fatal(res.Reason)
		}
	}
	var b bytes.Buffer
	if Main([]string{"disk-preview", "--state-dir", d.Path, "--policy", file, "--json"}, &b, &b) != 0 {
		t.Fatal(b.String())
	}
	var report struct {
		Filesystems []struct{ Free struct{ Sustained bool } }
	}
	if json.Unmarshal(b.Bytes(), &report) != nil || len(report.Filesystems) != 1 || !report.Filesystems[0].Free.Sustained {
		t.Fatal(b.String())
	}
}
