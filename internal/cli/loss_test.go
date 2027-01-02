package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func TestLossSampling(t *testing.T) {
	d := sweepFixture(t)
	targets := []policy.LossTarget{{Path: d, Kind: "build"}, {Path: d + "/.codex", Kind: "agent"}}
	sampler := lossSampler{}
	func() {
		defer checkSweepTree(t, d)()
		a := sampler.collect(context.Background(), targets, time.Second)
		if len(a) != 2 || a[0].Bytes == nil || a[1].Bytes == nil || a[0].Stamp == a[1].Stamp || a[0].Device == 0 {
			t.Fatalf("%+v", a)
		}
		b, _ := json.Marshal(a)
		if strings.Contains(string(b), "private-name") || strings.Contains(string(b), d) {
			t.Fatal("path leak")
		}
	}()
	if err := os.Symlink(d+"/private-name", d+"/alias"); err != nil {
		t.Fatal(err)
	}
	x := sampler.collect(context.Background(), targets, time.Second)
	if x[0].Bytes != nil || x[0].Gap != "incomplete" || x[1].Bytes == nil {
		t.Fatalf("%+v", x)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sampler.collect(ctx, targets, time.Second)[0].Gap != "timeout" || sampler.collect(context.Background(), targets, time.Second)[1].Bytes == nil {
		t.Fatal("cancellation must allow retry")
	}
}

func TestLossWatchHistory(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, root)()
	sd, err := state.Open(t.TempDir()+"/watch", true)
	if err != nil {
		t.Fatal(err)
	}
	p := policy.Default()
	p.Monitor.Loss = []policy.LossTarget{{Path: root, Kind: "project"}}
	sampler := lossSampler{}
	dev := sampler.collect(context.Background(), p.Monitor.Loss, time.Second)[0].Device
	previewSources(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	c := monitor.HostCollector{Src: newSources(), Budget: time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: root}}}
	r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
	for i := range 3 {
		c.Src.Now = func() time.Time { return time.Date(2026, 1, 1, 0, i, 0, 0, time.UTC) }
		c.Src.Statfs = func(string) (monitor.FSInfo, error) {
			n := uint64(400-3*i) << 30
			return monitor.FSInfo{Dev: dev, Avail: n, Free: n, Total: 500 << 30}, nil
		}
		v := watchOnce(context.Background(), p, &c, &r, sd, time.Minute, nil, &sampler)
		if !v.Recorded || (len(v.LossGaps) > 0) != (i == 0) || (len(v.LossAlerts) > 0) != (i == 1) {
			t.Fatalf("sample %d: %s %+v", i, v.RecordReason, v.LossAlerts)
		}
		if i == 1 {
			a := v.LossAlerts[0]
			if len(a.Changes) != 1 || a.Changes[0].Delta != 0 || a.Unattributed != 3<<30 || a.SwapDelta != nil {
				t.Fatalf("%+v", a)
			}
		}
		var b bytes.Buffer
		if err := report.WriteWatchJSON(&b, v, root); err != nil || strings.Contains(b.String(), root) || strings.Contains(b.String(), "private-name") || strings.Contains(b.String(), "stamp") {
			t.Fatal("unsafe watch output", err)
		}
	}
}

func TestLossWatchSlowProbe(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, root)()
	sd, err := state.Open(t.TempDir()+"/watch", true)
	if err != nil {
		t.Fatal(err)
	}
	p := policy.Default()
	p.Monitor.Loss = []policy.LossTarget{{Path: root, Kind: "project"}}
	previewSources(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	c := monitor.HostCollector{Src: newSources(), Budget: 2 * time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: root}}}
	c.Src.Statfs = func(string) (monitor.FSInfo, error) {
		time.Sleep(100 * time.Millisecond)
		return monitor.FSInfo{Dev: 7, Total: 500 << 30, Free: 400 << 30, Avail: 400 << 30}, nil
	}
	c.Probe = &monitor.ProbeConfig{Timeout: 4 * time.Second, Do: func(context.Context, string, time.Duration) monitor.ProbeResult {
		time.Sleep(3 * time.Second)
		return monitor.ProbeResult{Outcome: monitor.ProbeOK, Reason: monitor.ProbeReasonOK, HTTPStatus: 200, Latency: 3}
	}}
	r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
	v := watchOnce(context.Background(), p, &c, &r, sd, time.Minute, nil, &lossSampler{})
	if !v.Recorded || v.Sample.Overrun || v.Sample.Probe == nil || v.Sample.Probe.Latency != 3 {
		t.Fatalf("recording %q, overrun %v, probe %+v", v.RecordReason, v.Sample.Overrun, v.Sample.Probe)
	}
	if scopes := v.Sample.LossScopes; len(scopes) != 1 || scopes[0].Bytes == nil {
		t.Fatalf("probe consumed directory budget: %+v", scopes)
	}
}

func TestLossSkippedWalks(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, root)()
	targets := []policy.LossTarget{{Path: root, Kind: "build"}}
	var sampler lossSampler
	collect := func(budget time.Duration) monitor.LossScope {
		return sampler.collect(context.Background(), targets, budget)[0]
	}
	if x := collect(0); x.Gap != "budget_exhausted" || x.Bytes != nil {
		t.Errorf("no budget: %+v", x)
	}
	if x := collect(time.Second); x.Bytes == nil || x.Gap != "" {
		t.Errorf("retry: %+v", x)
	}

}

func TestLossWatchVisibleWriteError(t *testing.T) {
	a := monitor.LossReport{ID: strings.Repeat("a", 32), Device: 7, Lost: 3 << 30}
	v := watchResult(monitor.View{}, monitor.RecordResult{Reason: "flush failed", VisibleLoss: []monitor.LossReport{a}})
	var b bytes.Buffer
	if err := report.WriteWatchJSON(&b, v, ""); err != nil {
		t.Fatal(err)
	}
	var doc report.StatusJSON
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil || doc.Recorded || doc.Reason != "flush failed" || len(doc.LossAlerts) != 1 || doc.LossAlerts[0].ID != a.ID {
		t.Fatal(b.String())
	}
	b.Reset()
	if err := report.WriteWatchLine(&b, v, ""); err != nil || !strings.Contains(b.String(), "[not recorded: flush failed]") || strings.Count(b.String(), "RAPID LOSS device 7") != 1 {
		t.Fatal(b.String())
	}
}

func TestLossIndependentRetries(t *testing.T) {
	root := sweepFixture(t)
	targets := []policy.LossTarget{{Kind: "temp", Path: root}, {Kind: "build", Path: root + "/.codex"}}
	stalled := make(chan struct{})
	finished := make(chan struct{})
	var calls atomic.Int32
	l := lossSampler{walk: func(ctx context.Context, path string, limit int, exclude []hygiene.FileID, detail *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation) {
		if path == root && calls.Add(1) == 1 {
			<-stalled
			close(finished)
		}
		return hygiene.WatchInventory(ctx, path, limit, exclude, detail)
	}}
	for i := 0; i < 4; i++ {
		got := l.collect(t.Context(), targets, 80*time.Millisecond)
		if got[0].Gap != "timeout" || got[1].Bytes == nil || calls.Load() != 1 {
			t.Fatalf("%+v calls=%d", got, calls.Load())
		}
	}
	close(stalled)
	<-finished
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		if got := l.collect(t.Context(), targets, time.Second); got[0].Bytes != nil && len(l.pass.Recovered) == 1 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no recovery")
}
