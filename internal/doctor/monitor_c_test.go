package doctor

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
)

// T054: monitor-growth reports the configured targets and whether each path
// is currently an existing directory and not a symlink. Nothing is walked.
func TestDoctorMonitorGrowth(t *testing.T) {
	pr := probes(t, "linux")
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-growth"]; c.Status != Available || !strings.Contains(c.Reason, "no growth targets configured") {
		t.Fatalf("no targets = %+v", c)
	}
	dir := t.TempDir()
	okDir := filepath.Join(dir, "ok")
	os.Mkdir(okDir, 0o755)
	link := filepath.Join(dir, "link")
	os.Symlink(okDir, link)
	file := filepath.Join(dir, "file")
	os.WriteFile(file, nil, 0o600)
	pr.Growth = []monitor.GrowthTarget{
		{Label: "ok", Path: okDir}, {Label: "link", Path: link}, {Label: "file", Path: file}, {Label: "gone", Path: filepath.Join(dir, "gone")},
	}
	m = byName(Run(context.Background(), pr))
	if c := m["monitor-growth"]; c.Status != Partial || !strings.Contains(c.Reason, "4 target(s)") || !strings.Contains(c.Reason, "3 not measurable") {
		t.Fatalf("summary = %+v", c)
	}
	want := map[string]struct {
		status, reason string
	}{
		"ok":   {Available, "existing directory"},
		"link": {Unavailable, "symbolic link"},
		"file": {Unavailable, "not a directory"},
		"gone": {Unavailable, "does not exist"},
	}
	for label, w := range want {
		c := m["monitor-growth:"+label]
		if c.Status != w.status || !strings.Contains(c.Reason, w.reason) {
			t.Errorf("%s = %+v, want %s %q", label, c, w.status, w.reason)
		}
		if strings.Contains(c.Reason, dir) {
			t.Errorf("%s reason names the raw path: %q", label, c.Reason)
		}
	}
}

// T054: monitor-probe states the configuration and never contacts it.
func TestDoctorMonitorProbeNotContacted(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			c.Close()
		}
	}()
	pr := probes(t, "linux")
	m := byName(Run(context.Background(), pr))
	if c := m["monitor-probe"]; c.Status != Available || c.Reason != "not configured (no network access)" {
		t.Fatalf("unconfigured = %+v", c)
	}
	addr := "http://" + ln.Addr().String() + "/healthz"
	pr.ProbeAddress, pr.ProbeTimeout = addr, 2*time.Second
	m = byName(Run(context.Background(), pr))
	if c := m["monitor-probe"]; c.Status != Available || !strings.Contains(c.Reason, "configured "+addr) || !strings.Contains(c.Reason, "not contacted") {
		t.Fatalf("configured = %+v", c)
	}
	time.Sleep(100 * time.Millisecond)
	if conns.Load() != 0 {
		t.Fatalf("doctor contacted the probe address (%d connections)", conns.Load())
	}
}
