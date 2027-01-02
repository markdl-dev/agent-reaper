package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/timeline"
)

func fixtureBootID() string { return "fixture" }

func TestTimelineParserPrivacy(t *testing.T) {
	for _, args := range [][]string{
		{"watch", "-timeline", "--verdict", "-task-file=/tmp/client-name"},
		{"watch", "--verdict", "-task-file=/tmp/client-name"},
		{"watch", "-timeline", "--verdict", "/tmp/client-name"},
		{"watch", "--verdict", "-incident=client-name"},
		{"watch", "--verdict", "---task-file=/tmp/client-name"},
	} {
		code, out, diagnostic := run(args...)
		if code != ExitUsage || out != "" || diagnostic != "agent-reaper: invalid timeline arguments. See --help.\n" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, diagnostic)
		}
	}
}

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
					return []timeline.Frame{{At: start, Boot: strings.Repeat("a", 32)}}, nil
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
	sampler.configure(sd, "", fixtureBootID)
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
			sampler.configure(sd, "", fixtureBootID)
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

func TestTimelineVolumeCoverage(t *testing.T) {
	sd, err := state.Open(sweepFixture(t)+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Add(-2 * time.Minute)
	previewSources(t, now)
	c := monitor.HostCollector{Src: newSources(), Budget: time.Second}
	for i := 1; i <= 65; i++ {
		key := strconv.Itoa(i)
		c.Filesystems = append(c.Filesystems, monitor.FSTarget{Key: key, Path: key})
	}
	p := policy.Default()
	rec := monitor.Recorder{Dir: sd, Params: monitor.Params(p), Interval: time.Minute, Retention: 24 * time.Hour, Cap: 64 << 20, Window: monitor.HistoryWindow(p)}
	var sampler lossSampler
	sampler.configure(sd, "", fixtureBootID)
	for i := range 2 {
		c.Src.Now = func() time.Time { return now.Add(time.Duration(i) * time.Minute) }
		c.Src.Statfs = func(path string) (monitor.FSInfo, error) {
			dev, err := strconv.ParseUint(path, 10, 64)
			avail := uint64(8 << 30)
			if dev == 65 && i == 1 {
				avail -= 3 << 30
			}
			return monitor.FSInfo{Dev: dev, Avail: avail, Free: avail, Total: 10 << 30}, err
		}
		v := watchOnce(t.Context(), p, &c, &rec, sd, time.Minute, nil, &sampler)
		if !v.Recorded || len(v.Sample.Filesystems) != 65 || v.Timeline.Status != "recorded" ||
			!slices.Contains(v.Timeline.Gaps, "volumes_capped") || len(v.LossAlerts) != i {
			t.Fatal(v.RecordReason, v.Timeline, len(v.LossAlerts))
		}
		if i == 1 {
			var b bytes.Buffer
			id := v.LossAlerts[0].ID
			if Main([]string{"timeline", "--incident", id, "--state-dir", sd.Path}, &b, &b) != 0 ||
				!strings.Contains(b.String(), "incident "+id+" device 65") || !strings.Contains(b.String(), "volumes_capped") {
				t.Fatal(b.String())
			}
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
	l.configure(sd, "", fixtureBootID)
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
				sampler.configure(sd, "", fixtureBootID)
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
	l.configure(sd, "", fixtureBootID)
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
	l.configure(sd, "", fixtureBootID)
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

func TestTimelineBrokenPipe(t *testing.T) {
	if dir := os.Getenv("TEST_TIMELINE_PIPE_DIR"); dir != "" {
		os.Exit(Main([]string{"timeline", "--state-dir", dir}, os.Stdout, os.Stderr))
	}
	sd, err := state.Open(sweepFixture(t)+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	f := timeline.NewFrame(monitor.Sample{Time: time.Now(), Boot: "fixture"}, nil)
	if got := (timeline.Store{Dir: sd}).Append(t.Context(), f); got != "recorded" {
		t.Fatal(got)
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	read.Close()
	defer write.Close()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTimelineBrokenPipe$")
	cmd.Env = []string{"TEST_TIMELINE_PIPE_DIR=" + sd.Path}
	cmd.Stdout = write
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != ExitRuntime || !strings.Contains(diag.String(), "timeline or incident unavailable") {
		t.Fatal("closed stdout", err, diag.String())
	}
}

func TestTimelineMissedObservation(t *testing.T) {
	for _, reason := range []string{"missing_boot", "stale_subsample", "blocked"} {
		t.Run(reason, func(t *testing.T) {
			root := sweepFixture(t)
			sd, err := state.Open(root+"/state", true)
			if err != nil {
				t.Fatal(err)
			}
			var l lossSampler
			l.configure(sd, "", fixtureBootID)
			targets := []policy.LossTarget{{Kind: "build", Path: root}}
			v := monitor.View{Sample: monitor.Sample{Boot: "fixture", Time: time.Now().UTC().Add(-time.Minute)}}
			sample := func() *monitor.TimelineHealth {
				l.collect(t.Context(), targets, time.Second)
				return l.record(t.Context(), v, false)
			}
			if h := sample(); h.Status != "recorded" {
				t.Fatal(h)
			}
			want := "identity_unavailable"
			switch reason {
			case "blocked":
				want = "blocked"
				l.session.pending = make(chan *monitor.TimelineHealth, 1)
			case "missing_boot":
				v.Sample.Boot = ""
			case "stale_subsample":
				l.session.tracker.BootID = func() string { return "different" }
			}
			if err := os.Rename(root+"/private-name", root+"-outside"); err != nil {
				t.Fatal(err)
			}
			l.collect(t.Context(), targets, time.Second)
			if h := l.record(t.Context(), v, reason == "stale_subsample"); h.Status != want {
				t.Fatal(h)
			}
			if reason == "blocked" {
				l.session.pending <- &monitor.TimelineHealth{}
			}
			l.session.tracker.BootID = fixtureBootID
			v.Sample.Boot = "fixture"
			l.collect(t.Context(), targets, time.Second)
			v.Sample.Time = v.Sample.Time.Add(time.Second)
			h := l.record(t.Context(), v, reason == "blocked")
			if h.Status != "recorded" || h.Changes != 0 || !slices.Contains(h.Gaps, "baseline") || !slices.Contains(h.Gaps, "sample_gap") {
				t.Fatal("compared across missed sample", h)
			}
			if err := os.Rename(root+"-outside", root+"/private-name"); err != nil {
				t.Fatal(err)
			}
			v.Sample.Time = time.Now().UTC().Add(time.Minute)
			if h := sample(); h.Status != "recorded" || h.Changes != 1 || slices.Contains(h.Gaps, "sample_gap") {
				t.Fatal("did not resume comparisons", h)
			}
		})
	}
}

func TestTimelineStateSwap(t *testing.T) {
	for _, during := range []bool{false, true} {
		root := sweepFixture(t)
		sd, err := state.Open(root+"/state", true)
		if err != nil {
			t.Fatal(err)
		}
		var l lossSampler
		l.configure(sd, "", fixtureBootID)
		targets := []policy.LossTarget{{Kind: "build", Path: root}}
		v := monitor.View{Sample: monitor.Sample{Boot: "fixture", Time: time.Now().UTC().Add(-time.Minute)}}
		first := l.collect(t.Context(), targets, time.Second)[0]
		if first.Bytes == nil || l.record(t.Context(), v, false).Status != "recorded" {
			t.Fatal("baseline")
		}
		swap := func() {
			if err := os.Rename(sd.Path, root+"-old-state"); err != nil {
				t.Error(err)
				return
			}
			if err := os.Mkdir(sd.Path, 0700); err != nil {
				t.Error(err)
				return
			}
			if err := os.WriteFile(sd.Path+"/private", bytes.Repeat([]byte("x"), 16384), 0600); err != nil {
				t.Error(err)
			}
		}
		if during {
			l.walk = func(ctx context.Context, path string, limit int, exclude []hygiene.FileID, detail *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation) {
				swap()
				return hygiene.WatchInventory(ctx, path, limit, exclude, detail)
			}
			if x := l.collect(t.Context(), targets, time.Second)[0]; x.Bytes != nil || l.pass.Scopes[0].Bytes != nil {
				t.Fatal("kept walk across state swap")
			}
			if h := l.record(t.Context(), monitor.View{}, true); h.Status != "identity_unavailable" {
				t.Fatal("recorded across state swap", h)
			}
			l.walk = nil
		} else {
			swap()
		}
		for i := range 2 {
			x := l.collect(t.Context(), targets, time.Second)[0]
			if x.Bytes == nil || *x.Bytes != *first.Bytes || x.Stamp == first.Stamp {
				t.Fatal("replacement state counted or stale exclusion", x)
			}
			v.Sample.Time = v.Sample.Time.Add(time.Minute)
			h := l.record(t.Context(), v, false)
			if h.Status != "recorded" || h.Changes != 0 || slices.Contains(h.Gaps, "baseline") != (i == 0) || slices.Contains(h.Gaps, "sample_gap") != (during && i == 0) {
				t.Fatal("recorder observed itself", h)
			}
		}
	}
}

func TestTimelineTimeoutPresence(t *testing.T) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(root+"/"+name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	src, dst := root+"/a/file", root+"/b/file"
	if err := os.WriteFile(src, bytes.Repeat([]byte("x"), 8192), 0600); err != nil {
		t.Fatal(err)
	}
	targets := []policy.LossTarget{{Path: root + "/a", Kind: "temp"}, {Path: root + "/b", Kind: "build"}}
	var l lossSampler
	l.configure(sd, "", fixtureBootID)
	release := make(chan struct{})
	stall := false
	l.walk = func(ctx context.Context, path string, limit int, exclude []hygiene.FileID, detail *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation) {
		inv, files := hygiene.WatchInventory(ctx, path, limit, exclude, detail)
		if path == targets[1].Path && stall {
			<-release
		}
		return inv, files
	}
	sample := func() timeline.Frame {
		l.collect(t.Context(), targets, time.Second)
		f := timeline.NewFrame(monitor.Sample{Time: time.Now(), Boot: "fixture"}, nil)
		l.session.tracker.Observe(t.Context(), &f, l.pass)
		return f
	}
	if f := sample(); f.Scopes[0].Bytes == nil || *f.Scopes[0].Bytes == 0 || f.Scopes[1].Bytes == nil {
		t.Fatal("missing baseline", f)
	}
	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	stall = true
	f := sample()
	defer close(release)
	if f.Scopes[0].Bytes == nil || f.Scopes[1].Gap != "timeout" || f.Scopes[1].Bytes != nil || len(f.Changes) != 0 {
		t.Error("false disappearance or lost timeout", f)
	}
	if len(l.pass.Files[1]) != 1 {
		t.Error("missing presence")
	}
	for _, obs := range l.pass.Files[1] {
		if obs != (hygiene.FileObservation{}) {
			t.Error("timeout supplied allocation", obs)
		}
	}
	if err := os.Rename(dst, src); err != nil {
		t.Fatal(err)
	}
	if f := sample(); len(f.Changes) != 0 || len(l.pass.Files[1]) != 0 {
		t.Error("false creation or stale sighting", f.Changes, l.pass.Files[1])
	}
	if err := os.Truncate(src, 0); err != nil {
		t.Fatal(err)
	}
	if f := sample(); len(f.Changes) != 1 || f.Changes[0].Delta >= 0 {
		t.Fatal("lost measured change", f)
	}
}

func TestTimelineRecorderAliases(t *testing.T) {
	root := sweepFixture(t)
	sd, err := state.Open(root+"/state", true)
	if err != nil {
		t.Fatal(err)
	}
	var targets []policy.LossTarget
	for _, name := range []string{"timeline", "samples"} {
		path, err := sd.Subdir(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+"/private", []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
		targets = append(targets, policy.LossTarget{Path: path, Kind: "build"})
	}
	var l lossSampler
	l.configure(sd, "", fixtureBootID)
	l.walk = func(ctx context.Context, path string, limit int, exclude []hygiene.FileID, detail *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation) {
		// Simulate a bind mount whose ancestors do not include state.
		return hygiene.WatchInventory(ctx, path, limit, exclude[1:], detail)
	}
	for i, s := range l.collect(t.Context(), targets, time.Second) {
		if s.Bytes != nil || l.pass.Scopes[i].Bytes != nil || len(l.pass.Files[i]) != 0 {
			t.Errorf("counted recorder through alias %d: %+v", i, s)
		}
	}
}

func TestTimelineRecorderSwap(t *testing.T) {
	for _, tc := range []struct{ name, from, to string }{
		{"replace timeline", "timeline", "old"},
		{"replace samples", "samples", "old"},
		{"rename timeline to samples", "timeline", "samples"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := sweepFixture(t)
			sd, err := state.Open(root+"/state", true)
			if err != nil {
				t.Fatal(err)
			}
			dir, err := sd.Subdir(tc.from)
			if err != nil {
				t.Fatal(err)
			}
			var l lossSampler
			l.configure(sd, "", fixtureBootID)
			l.walk = func(ctx context.Context, path string, limit int, exclude []hygiene.FileID, detail *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation) {
				inv, files := hygiene.WatchInventory(ctx, path, limit, exclude, detail)
				if err := os.Rename(dir, sd.Path+"/"+tc.to); err != nil {
					t.Error(err)
				}
				if tc.to == "old" {
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Error(err)
					}
				}
				return inv, files
			}
			s := l.collect(t.Context(), []policy.LossTarget{{Path: root, Kind: "build"}}, time.Second)[0]
			if !l.unsafeState || s.Bytes != nil || l.pass.Scopes[0].Bytes != nil || len(l.pass.Files[0]) != 0 {
				t.Fatal("kept walk across recorder swap", s)
			}
		})
	}
}
