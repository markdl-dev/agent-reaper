package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/timeline"
)

func TestTimelineQueryDeadline(t *testing.T) {
	for _, stage := range []string{"reader", "text", "json", "diagnostic"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				stalled := blockedSweepWriter{make(chan struct{}), make(chan struct{})}
				var output bytes.Buffer
				var out io.Writer = stalled
				var diag io.Writer = io.Discard
				if stage == "reader" {
					out = &output
				} else if stage == "diagnostic" {
					diag = stalled
				}
				read := func(context.Context) ([]timeline.Frame, error) {
					if stage == "reader" {
						close(stalled.started)
						<-stalled.release // Simulate a filesystem call that ignores cancellation.
					} else {
						time.Sleep(1500 * time.Millisecond)
					}
					if stage == "diagnostic" {
						return nil, io.ErrUnexpectedEOF
					}
					return []timeline.Frame{{At: start}}, nil
				}
				done := make(chan int, 1)
				go func() {
					done <- runTimelineQuery(&options{json: stage == "json"}, out, diag, read)
				}()
				<-stalled.started
				select {
				case code := <-done:
					if code != ExitRuntime || time.Since(start) != 2*time.Second {
						t.Errorf("exit %d after %v", code, time.Since(start))
					}
				case <-time.After(3 * time.Second):
					t.Error("query waited for stalled I/O")
				}
				close(stalled.release)
				synctest.Wait()
				if output.Len() != 0 {
					t.Fatal("late query output")
				}
			})
		})
	}
}

func TestTimelineWatchQuery(t *testing.T) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	for _, args := range [][]string{{"timeline", "--state-dir", sd.Path}, {"watch", "--task-file", root}, {"timeline", "--incident", "PRIVATE_SECRET"}} {
		if Main(args, &b, &b) == 0 || strings.Contains(b.String(), "PRIVATE_SECRET") {
			t.Fatal(b.String())
		}
	}
	if entries, _ := os.ReadDir(sd.Path); len(entries) != 0 {
		t.Fatal("created state")
	}
	p := policy.Default()
	p.Monitor.Loss = []policy.LossTarget{{Path: root, Kind: "worktree"}}
	sampler := lossSampler{}
	sampler.configure(sd, "")
	dev := sampler.collect(t.Context(), p.Monitor.Loss, time.Second)[0].Device
	now := time.Now().UTC().Add(-20 * time.Minute)
	previewSources(t, now)
	c := monitor.HostCollector{Src: newSources(), Budget: time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: root}, {Key: "alias", Path: root}}}
	r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
	var id string
	for i := 0; i <= 16; i++ {
		c.Src.Now = func() time.Time { return now.Add(time.Duration(i) * time.Minute) }
		c.Src.Statfs = func(string) (monitor.FSInfo, error) {
			n := uint64(400) << 30
			if i > 0 {
				n -= 3 << 30
				n += uint64(i) * 1024
			}
			return monitor.FSInfo{Dev: dev, Avail: n, Free: n, Total: 500 << 30}, nil
		}
		if i == 1 {
			if err := os.WriteFile(root+"/private-name", bytes.Repeat([]byte("SECRET"), 4096), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if i == 4 {
			sampler = lossSampler{}
			sampler.configure(sd, "")
		}
		v := watchOnce(context.Background(), p, &c, &r, sd, time.Minute, nil, &sampler)
		if !v.Recorded || v.Timeline == nil || v.Timeline.Status != "recorded" {
			t.Fatal(v.RecordReason, v.Timeline)
		}
		if i == 1 {
			id = v.LossAlerts[0].ID
			b.Reset()
			if report.WriteWatchLine(&b, v, "") != nil || !strings.Contains(b.String(), "alert_id="+id) {
				t.Fatal("missing incident ID", b.String())
			}
		}
		b.Reset()
		if report.WriteWatchJSON(&b, v, "") != nil || !strings.Contains(b.String(), "\"timeline\"") {
			t.Fatal("watch health")
		}
	}
	for _, args := range [][]string{{"timeline", "--incident", id, "--state-dir", sd.Path}, {"timeline", "--state-dir", sd.Path, "--incident", id, "--json"}} {
		b.Reset()
		if Main(args, &b, &b) != 0 || !strings.Contains(b.String(), id) || strings.Contains(b.String(), "SECRET") || strings.Contains(b.String(), root) {
			t.Fatal(b.String())
		}
		if args[len(args)-1] == "--json" {
			var result timeline.Report
			if err := json.Unmarshal(b.Bytes(), &result); err != nil || len(result.Incidents) != 1 || len(result.Frames) != 17 || len(result.Frames[0].Volumes) != 1 {
				t.Fatal("query", err)
			}
			x := result.Incidents[0]
			if x.Fifteen.AvailableDelta == nil || *x.Fifteen.AvailableDelta != 15360 || len(x.Fifteen.Scopes) != 1 || x.Fifteen.Scopes[0].Retained <= 0 {
				t.Fatal(x)
			}
			for i, f := range result.Frames {
				if len(f.Scopes) != 1 || f.Scopes[0].Kind != "worktree" {
					t.Fatal("lost timeline classification")
				}
				if i != 1 && len(f.Changes) > 0 {
					t.Fatal("self observation")
				}
			}
			out, _ := json.Marshal(x)
			t.Log(string(out))
		}
	}
}

func TestTimelineShortWrite(t *testing.T) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root+"/.git", []byte("SECRET"), 0600); err != nil {
		t.Fatal(err)
	}
	targets := []policy.LossTarget{{Kind: "worktree", Path: root}}
	var l lossSampler
	l.configure(sd, "")
	v := monitor.View{Sample: monitor.Sample{Boot: "fixture", Time: time.Now().UTC().Add(-time.Minute)}}
	if l.collect(t.Context(), targets, time.Second)[0].Gap != "incomplete" {
		t.Fatal("G must retain protected gap")
	}
	if got := l.record(t.Context(), v, false); got.Status != "recorded" {
		t.Fatal(got)
	}
	file := root + "/short"
	for _, data := range [][]byte{bytes.Repeat([]byte("SECRET"), 2048), nil} {
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		l.collect(t.Context(), targets, time.Second)
		if got := l.record(t.Context(), monitor.View{}, true); got.Status != "recorded" || got.Changes != 1 {
			t.Fatal(got)
		}
	}
	rows, err := l.session.store.Read(t.Context())
	if err != nil || len(rows) != 3 || rows[1].Changes[0].Delta <= 0 || rows[1].Changes[0].Link != 0 || rows[2].Changes[0].Delta != -rows[1].Changes[0].Delta || rows[1].Scopes[0].Gap != "protected_excluded" {
		t.Fatal(rows, err)
	}
}

func TestTimelineOptIn(t *testing.T) {
	root := sweepFixture(t)
	now := time.Now().UTC()
	previewSources(t, now)
	withFake(t, proc.NewFakeSnapshot(1, 501, now), nil)
	old := newOpenFiles
	newOpenFiles = func(context.Context, []int) map[int]int { return nil }
	t.Cleanup(func() { newOpenFiles = old })
	for _, enabled := range []bool{false, true} {
		sd, err := state.Open(root+map[bool]string{true: "/on", false: "/off"}[enabled], true)
		if err != nil {
			t.Fatal(err)
		}
		args := []string{"watch", "--count", "1", "--json", "--state-dir", sd.Path}
		if enabled {
			args = append(args, "--timeline", "--task-file", root+"/missing-declaration")
		}
		code, out, diag := run(args...)
		var v report.StatusJSON
		if code != 0 || json.Unmarshal([]byte(out), &v) != nil || !v.Recorded || enabled != (v.Timeline != nil) || strings.Contains(out+diag, "missing-declaration") {
			t.Fatal(code, diag, v.Reason)
		}
		if _, err := os.Stat(sd.Path + "/timeline/events.db"); enabled != (err == nil) {
			t.Fatal("unexpected opt-in state")
		}
		if enabled {
			if v.Timeline.Status != "recorded" || !strings.Contains(out, "task_unavailable") {
				t.Fatal(v.Timeline)
			}
			if c, text, _ := run("timeline", "--state-dir", sd.Path); c != 0 || !strings.Contains(text, "task_unavailable") {
				t.Fatal("missing task gap")
			}
		}
	}
}

func TestTimelineModeChange(t *testing.T) {
	for _, startEnabled := range []bool{false, true} {
		root := sweepFixture(t)
		sd, err := state.Open(root+"/state", true)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sd.Path+"/private", bytes.Repeat([]byte("x"), 16384), 0600); err != nil {
			t.Fatal(err)
		}
		p := policy.Default()
		p.Monitor.Loss = []policy.LossTarget{{Path: root, Kind: "build"}}
		var sampler lossSampler
		dev := sampler.collect(t.Context(), p.Monitor.Loss, time.Second)[0].Device
		now := time.Now().UTC().Add(-time.Hour)
		previewSources(t, now)
		c := monitor.HostCollector{Src: newSources(), Budget: time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: root}}}
		r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
		for i := range 2 {
			sampler = lossSampler{}
			if (i == 0) == startEnabled {
				sampler.configure(sd, "")
			}
			c.Src.Now = func() time.Time { return now.Add(time.Duration(i) * time.Minute) }
			c.Src.Statfs = func(string) (monitor.FSInfo, error) {
				n := uint64(400-3*i) << 30
				return monitor.FSInfo{Dev: dev, Avail: n, Free: n, Total: 500 << 30}, nil
			}
			v := watchOnce(t.Context(), p, &c, &r, sd, time.Minute, nil, &sampler)
			if !v.Recorded || v.Sample.LossScopes[0].Bytes == nil {
				t.Fatal(v.RecordReason)
			}
			if i == 1 && (len(v.LossAlerts) != 1 || len(v.LossAlerts[0].Changes) != 0 || v.LossAlerts[0].CreditScope != 0) {
				t.Fatal("credited different coverage", v.LossAlerts)
			}
		}
	}
}

func TestTimelineSubsampleRecovery(t *testing.T) {
	t.Run("complete", func(t *testing.T) { checkSubsampleRecovery(t, false) })
	t.Run("protected", func(t *testing.T) { checkSubsampleRecovery(t, true) })
}

func checkSubsampleRecovery(t *testing.T, protected bool) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	p := policy.Default()
	p.Monitor.Loss = []policy.LossTarget{{Path: root, Kind: "build"}}
	if protected {
		p.Monitor.Loss[0].Kind = "worktree"
		if err := os.WriteFile(root+"/.git", []byte("SECRET"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var l lossSampler
	l.configure(sd, "")
	pending := make(chan walkResult, 1)
	l.pending[0] = pending
	now := time.Now().UTC().Add(-time.Minute)
	previewSources(t, now)
	c := monitor.HostCollector{Src: newSources(), Budget: time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: root}}}
	r := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
	host := func() monitor.View {
		c.Src.Now = func() time.Time { return now }
		v := watchOnce(t.Context(), p, &c, &r, sd, time.Minute, nil, &l)
		if !v.Recorded || v.Timeline.Status != "recorded" {
			t.Fatal(v.RecordReason, v.Timeline)
		}
		return v
	}
	if v := host(); v.Sample.LossScopes[0].Gap != "timeout" {
		t.Fatal("missing timeout")
	}
	pending <- walkResult{}
	l.between(t.Context(), p.Monitor.Loss, time.Now().Add(6*time.Second))
	if len(l.pass.Recovered) != 1 {
		t.Fatal("no intermediate recovery")
	}
	rows, err := l.session.store.Read(t.Context())
	if err != nil || len(rows) != 2 || !rows[1].FilesOnly || !slices.Contains(rows[1].Gaps, "recovered") {
		t.Fatal("missing stored recovery", rows, err)
	}
	if protected && rows[1].Scopes[0].Gap != "protected_excluded" {
		t.Fatal("lost protected exclusion")
	}
	now = time.Now().UTC()
	v := host()
	var out bytes.Buffer
	var doc report.StatusJSON
	if report.WriteWatchJSON(&out, v, "") != nil || json.Unmarshal(out.Bytes(), &doc) != nil ||
		doc.Timeline == nil || !slices.Equal(doc.Timeline.Recovered, []int{1}) {
		t.Fatal(out.String())
	}
	if protected {
		if v.Sample.LossScopes[0].Gap != "incomplete" || len(doc.LossRecovered) != 0 {
			t.Fatal("credited protected subset")
		}
	} else if !slices.Equal(doc.LossRecovered, []int{1}) {
		t.Fatal("missing ordinary recovery")
	}
	now = time.Now().UTC()
	if next := host(); len(next.LossRecovered) != 0 || len(next.Timeline.Recovered) != 0 {
		t.Fatal("duplicate recovery")
	}
}

func TestTimelineMissingBoot(t *testing.T) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	var l lossSampler
	l.configure(sd, "")
	at := time.Now().UTC()
	for i, boot := range []string{"fixture", "", "fixture", "fixture"} {
		l.collect(t.Context(), []policy.LossTarget{{Path: root, Kind: "build"}}, time.Second)
		v := monitor.View{Sample: monitor.Sample{Time: at.Add(time.Duration(i) * time.Minute), Boot: boot}}
		h := l.record(t.Context(), v, false)
		want := "recorded"
		if i == 1 {
			want = "identity_unavailable"
		}
		if h.Status != want || slices.Contains(h.Gaps, "sample_gap") != (i == 2) {
			t.Fatal(i, h)
		}
	}
	rows, err := l.session.store.Read(t.Context())
	if err != nil || len(rows) != 3 || !slices.Contains(rows[1].Gaps, "sample_gap") {
		t.Fatal(rows, err)
	}
}
