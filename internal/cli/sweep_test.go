package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/paths"
)

func sweepFixture(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(d)
	t.Setenv("HOME", d+"/home")
	t.Setenv("XDG_STATE_HOME", d+"/state")
	t.Setenv("XDG_CONFIG_HOME", d+"/config")
	state, err := paths.System().StateDir()
	if err != nil {
		t.Fatal(err)
	}
	root := d + "/root"
	for _, dir := range []string{root + "/.codex", state, d + "/home", d + "/config"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		root + "/private-name":   "ordinary",
		root + "/.codex/example": "tool",
		state + "/sentinel":      "unchanged",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// Include the entire sandbox so new siblings and writes outside the scan root count.
func checkSweepTree(t *testing.T, base string) func() {
	t.Helper()
	type entry struct {
		info os.FileInfo
		data string
	}
	snapshot := func() map[string]entry {
		tree := make(map[string]entry)
		err := filepath.Walk(base, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			var data []byte
			switch {
			case info.Mode().IsRegular():
				data, err = os.ReadFile(path)
			case info.Mode()&os.ModeSymlink != 0:
				var target string
				target, err = os.Readlink(path)
				data = []byte(target)
			}
			tree[path] = entry{info, string(data)}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return tree
	}
	before := snapshot()
	return func() {
		t.Helper()
		after := snapshot()
		if len(before) != len(after) {
			t.Fatalf("sandbox entries changed from %d to %d", len(before), len(after))
		}
		for path, a := range before {
			b, ok := after[path]
			if !ok || !os.SameFile(a.info, b.info) || a.info.Mode() != b.info.Mode() || !a.info.ModTime().Equal(b.info.ModTime()) || a.data != b.data {
				t.Fatalf("changed sandbox entry %s", path)
			}
		}
	}
}

func TestDiskSweepUsage(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"disk-sweep", "--help"}} {
		var out bytes.Buffer
		if Main(args, &out, io.Discard) != ExitOK {
			t.Fatalf("help failed for %v", args)
		}
		for _, want := range []string{
			"--below-bytes <n> | --pressure (warning | critical)",
			"--review requires one explicit --root and cannot be combined with --system",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%v missing %q", args, want)
			}
		}
	}
}

func TestDiskSweepInvalidPressure(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	defer check()
	for _, flags := range [][]string{
		{"--pressure="},
		{"--pressure=warning", "--pressure="},
		{"--pressure=", "--below-bytes=1"},
		{"--pressure=unknown", "--pressure=warning"},
		{"--pressure", "WARNING", "--pressure", "critical"},
		{"--pressure=warning", "--pressure=bad", "--pressure=critical"},
		{"--pressure=critical", "--below-bytes=1"},
	} {
		var out bytes.Buffer
		args := append([]string{"--root", d, "--json"}, flags...)
		if code := runSweep(args, nil, &out, io.Discard); code != ExitUsage || out.Len() != 0 {
			t.Errorf("%v: exit %d, wrote %d bytes", flags, code, out.Len())
		}
	}
}

func TestDiskSweepValidPressure(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for _, level := range []string{"warning", "critical"} {
		var out bytes.Buffer
		args := []string{"--root", root, "--json", "--pressure", level}
		if code := runSweep(args, nil, &out, io.Discard); code != ExitOK || !json.Valid(out.Bytes()) {
			t.Errorf("%s: exit %d, output %q", level, code, out.String())
		}
	}
}

func TestDiskSweep(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	for _, args := range [][]string{
		{},
		{"--root", d, "--below-bytes", "0"},
		{"--root", d, "--below-bytes=0", "--pressure", "warning"},
		{"--root", d, "--entries", "10001"},
		{"--root", d, "--interval", "1ms"},
		{"--root", "private-name"},
		{"--system", "--root", d},
		{"--root", d, "--approve"},
	} {
		var b bytes.Buffer
		if Main(append([]string{"disk-sweep"}, args...), &b, &b) != ExitUsage || strings.Contains(b.String(), "private-name") {
			t.Fatal(b.String())
		}
	}
	for _, n := range []int64{1, 9223372036854775807} {
		var b bytes.Buffer
		if Main([]string{"disk-sweep", "--root", d, "--json", "--below-bytes", fmt.Sprint(n)}, &b, &b) != 0 || !json.Valid(b.Bytes()) || strings.Contains(b.String(), "private-name") || strings.Contains(b.String(), d) {
			t.Fatal(b.String())
		}
		var event sweepEvent
		if err := json.Unmarshal(b.Bytes(), &event); err != nil || event.Report == nil || len(event.Report.Roots) != 1 {
			t.Fatal(b.String())
		}
		r := event.Report.Roots[0]
		walk := r.Available < n
		if !r.CapacityKnown || (len(r.Largest) > 0) != walk || (r.Gaps["threshold_not_met"] > 0) == walk {
			t.Fatalf("threshold %d: %s", n, b.String())
		}
		check()
	}
}

func TestDiskReviewWrongID(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	limits := hygiene.Limits{Entries: 10, Depth: 3, Budget: time.Second}
	preview := hygiene.Sweep(t.Context(), []string{d}, limits)
	check()
	if !preview.Roots[0].Complete {
		t.Fatal("incomplete fixture preview")
	}
	for _, tc := range []struct{ verb, stages string }{
		{"approve", "preview,unresolved"},
		{"ack", "preview,requested,unresolved"},
		{"claim", "preview,requested,acknowledged,unresolved"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			defer check()
			var input bytes.Buffer
			var stages []string
			emit := func(e sweepEvent) bool {
				stages = append(stages, e.Stage)
				if e.Stage == "preview" {
					for _, verb := range []string{"approve", "ack", "claim"} {
						id := e.ID
						if verb == tc.verb {
							id = "0" + e.ID[1:]
							if id == e.ID {
								id = "1" + e.ID[1:]
							}
						}
						fmt.Fprintln(&input, verb, id)
					}
				} else if e.Report != nil || e.Comparison != nil {
					t.Error("unexpected remeasurement")
				}
				return true
			}
			// A nil pin makes any attempt to remeasure fail the test.
			code := localReview(t.Context(), &input, emit, sweepEvent{Report: &preview}, nil, limits)
			if code != ExitRefused || strings.Join(stages, ",") != tc.stages {
				t.Fatalf("exit %d, stages %v", code, stages)
			}
		})
	}
}

func TestDiskReview(t *testing.T) {
	for _, reply := range []string{"approve", "wrong", "claim", "refuse", "replace"} {
		t.Run(reply, func(t *testing.T) {
			d := sweepFixture(t)
			check := checkSweepTree(t, filepath.Dir(d))
			in, send := io.Pipe()
			out, read := io.Pipe()
			defer send.Close()
			defer out.Close()
			done := make(chan int, 1)
			go func() {
				defer in.Close()
				done <- runSweep([]string{"--root", d, "--review", "--json"}, in, read, io.Discard)
				read.Close()
			}()
			var m sweepEvent
			dec := json.NewDecoder(out)
			if err := dec.Decode(&m); err != nil || m.ID == "" || m.Stage != "preview" || m.Report == nil || len(m.Report.Roots) != 1 || !m.Report.Roots[0].Complete || m.Report.Roots[0].Logical != 12 {
				t.Fatal(m, err)
			}
			check()
			verb := reply
			if reply == "replace" {
				verb = "approve"
				if err := os.Rename(d, d+".original"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(d, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(d+"/outside", []byte("outside"), 0600); err != nil {
					t.Fatal(err)
				}
				check = checkSweepTree(t, filepath.Dir(d))
			}
			if _, err := fmt.Fprintln(send, verb, m.ID); err != nil {
				t.Fatal(err)
			}
			var claimSent, claimedAt time.Time
			var states []string
			for {
				var s sweepEvent
				if err := dec.Decode(&s); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				if s.ID != m.ID {
					t.Fatal("review ID changed")
				}
				switch s.Stage {
				case "requested", "acknowledged":
					check()
					next := "ack"
					if s.Stage == "acknowledged" {
						next = "claim"
						claimSent = time.Now()
					}
					if _, err := fmt.Fprintln(send, next, m.ID); err != nil {
						t.Fatal(err)
					}
				case "completion-claimed":
					claimedAt = s.ClaimedAt
					if claimedAt.Before(claimSent) || claimedAt.After(time.Now()) {
						t.Fatal("invalid claim receipt", claimedAt)
					}
				case "unresolved":
					if !s.ClaimedAt.Equal(claimedAt) {
						t.Fatal("claim timestamp changed")
					}
					if reply == "approve" || reply == "replace" {
						checkRemeasurement(t, s, reply == "replace")
						if reply == "approve" {
							before, after := m.Report.Roots[0], s.Report.Roots[0]
							if !claimSent.After(before.At) || !after.CapacityAt.After(claimedAt) || after.At.Before(after.CapacityAt) {
								t.Fatal("remeasurement out of order")
							}
						}
					} else if s.Report != nil || s.Comparison != nil {
						t.Fatal("unexpected remeasurement")
					}
				}
				states = append(states, s.Stage)
			}
			code := <-done
			check()
			if reply == "approve" || reply == "replace" {
				want := ExitOK
				if reply == "replace" {
					want = ExitRefused
				}
				if code != want || strings.Join(states, ",") != "requested,acknowledged,completion-claimed,unresolved" {
					t.Fatal(code, states)
				}
			} else {
				want := "unresolved"
				if reply == "refuse" {
					want = "refused"
				}
				if code != ExitRefused || strings.Join(states, ",") != want {
					t.Fatal(code, states)
				}
			}
		})
	}
}

func checkRemeasurement(t *testing.T, s sweepEvent, replaced bool) {
	t.Helper()
	if s.Report == nil || len(s.Report.Roots) != 1 || s.Comparison == nil || s.Comparison.Verified {
		t.Fatalf("invalid comparison: %+v", s)
	}
	r := s.Report.Roots[0]
	if replaced {
		if s.Comparison.Comparable || r.Complete || r.Entries != 0 || r.CapacityKnown || r.Identity != "" || r.Gaps["changed"] == 0 {
			t.Errorf("replacement observed: %+v", r)
		}
	} else if !s.Comparison.Comparable || s.Comparison.AllocationDelta != 0 || !r.Complete || r.Logical != 12 {
		t.Fatalf("unexpected remeasurement: %+v", r)
	}
}

func TestDiskPeriodic(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	var b bytes.Buffer
	calls := 0
	wait := func(ctx context.Context, d time.Duration) bool { calls++; return d == time.Minute }
	args := []string{"--root", d, "--interval=2m", "--interval=1m", "--count=2", "--count=3",
		"--depth=1", "--depth=64", "--entries=1", "--entries=10000", "--budget=1s", "--budget=60s"}
	if sweepCommand(t.Context(), args, nil, &b, &b, wait) != 0 || calls != 2 || strings.Count(b.String(), "complete=true") != 3 {
		t.Fatal(b.String())
	}
	check()
	if err := os.Symlink(d, d+"/link"); err != nil {
		t.Fatal(err)
	}
	defer checkSweepTree(t, filepath.Dir(d))()
	if runSweep([]string{"--root", d, "--review"}, nil, &b, &b) != ExitRefused {
		t.Fatal(b.String())
	}
}

func TestDiskReviewDeadline(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	for _, stage := range []string{"preview", "requested", "acknowledged"} {
		t.Run(stage, func(t *testing.T) {
			defer check()
			synctest.Test(t, func(t *testing.T) {
				at := time.Now().UTC()
				report := hygiene.Snapshot{Roots: []hygiene.Inventory{{At: at, Complete: true}}}
				in, send := io.Pipe()
				defer send.Close()
				defer in.Close()
				var last string
				emit := func(e sweepEvent) bool {
					if e.Deadline == nil || !e.Deadline.Equal(at.Add(time.Hour)) {
						t.Errorf("wrong deadline at %s: %v", e.Stage, e.Deadline)
					}
					if e.Stage == "unresolved" {
						if last != stage || e.Report != nil || e.Comparison != nil {
							t.Errorf("unexpected expiry after %s: %+v", last, e)
						}
					} else if e.Stage != stage {
						verb := map[string]string{"preview": "approve", "requested": "ack"}[e.Stage]
						go func() {
							time.Sleep(10 * time.Minute)
							fmt.Fprintln(send, verb, e.ID)
						}()
					}
					last = e.Stage
					return true
				}
				code := localReview(t.Context(), in, emit, sweepEvent{Report: &report}, nil, hygiene.Limits{})
				if code != ExitRuntime || last != "unresolved" || time.Since(at) != time.Hour {
					t.Fatalf("exit %d at %v, stage %s", code, time.Since(at), last)
				}
			})
		})
	}
}

func TestDiskReviewBlockedOutput(t *testing.T) {
	for _, stage := range []string{"preview", "requested", "acknowledged", "completion-claimed", "unresolved"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				at := time.Now()
				report := hygiene.Snapshot{Roots: []hygiene.Inventory{{At: at}}}
				var in bytes.Buffer
				release := make(chan struct{})
				defer close(release)
				blocked := make(chan struct{})
				emit := func(e sweepEvent) bool {
					if e.Stage == stage {
						close(blocked)
						<-release
						return false
					}
					if e.Stage == "preview" && stage != "unresolved" {
						for _, verb := range []string{"approve", "ack", "claim"} {
							fmt.Fprintln(&in, verb, e.ID)
						}
					}
					return true
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan int, 1)
				go func() {
					done <- localReview(ctx, &in, emit, sweepEvent{Report: &report}, nil, hygiene.Limits{})
				}()
				<-blocked
				wantElapsed := time.Hour
				if stage != "preview" {
					wantElapsed = 0
					cancel()
				}
				select {
				case code := <-done:
					if code != ExitRuntime || time.Since(at) != wantElapsed {
						t.Fatalf("exit %d after %v", code, time.Since(at))
					}
				case <-time.After(time.Hour + time.Second):
					t.Fatal("blocked output stalled review")
				}
			})
		})
	}
}

func TestDiskSweepCapacityTimes(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	var out bytes.Buffer
	if runSweep([]string{"--root", root, "--json", "--below-bytes=1"}, nil, &out, io.Discard) != ExitOK {
		t.Fatal(out.String())
	}
	var event struct {
		Report struct {
			Roots []struct {
				CapacityAt time.Time `json:"capacity_at"`
				At         time.Time
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &event); err != nil {
		t.Fatal(err)
	}
	if len(event.Report.Roots) != 1 {
		t.Fatal(out.String())
	}
	r := event.Report.Roots[0]
	if r.CapacityAt.IsZero() || r.CapacityAt.After(r.At) {
		t.Fatal(out.String())
	}
}

func TestDiskSweepBlockedInventory(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	synctest.Test(t, func(t *testing.T) {
		writer := blockedSweepWriter{make(chan struct{}), make(chan struct{})}
		defer close(writer.release)
		start := time.Now()
		done := make(chan int, 1)
		go func() {
			done <- sweepCommand(t.Context(), []string{"--root", root, "--json", "--budget=1s"}, nil, writer, io.Discard, nil)
		}()
		<-writer.started
		select {
		case code := <-done:
			if code != ExitRuntime || time.Since(start) != time.Second {
				t.Fatalf("exit %d after %v", code, time.Since(start))
			}
		case <-time.After(2 * time.Second):
			t.Fatal("blocked inventory write exceeded budget")
		}
	})
}

type blockedSweepWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w blockedSweepWriter) Write(p []byte) (int, error) {
	close(w.started)
	<-w.release
	return len(p), nil
}

func TestDiskSweepOutputCancellation(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for name, args := range map[string][]string{
		"help":      {"--help"},
		"usage":     {"--invalid"},
		"inventory": {"--root", root},
		"preview":   {"--root", root, "--review", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				w := blockedSweepWriter{make(chan struct{}), make(chan struct{})}
				defer close(w.release)
				done := make(chan int, 1)
				go func() {
					done <- sweepCommand(ctx, args, strings.NewReader(""), w, w, nil)
				}()
				<-w.started
				cancel()
				select {
				case code := <-done:
					if code != ExitRuntime {
						t.Fatal(code)
					}
				case <-time.After(time.Second):
					t.Fatal("cancellation did not stop write wait")
				}
			})
		})
	}
}

func TestDiskReviewBlockedExpiryNotice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now()
		report := hygiene.Snapshot{Roots: []hygiene.Inventory{{At: at}}}
		in, send := io.Pipe()
		defer send.Close()
		defer in.Close()
		release := make(chan struct{})
		defer close(release)
		emit := func(e sweepEvent) bool {
			if e.Stage == "unresolved" {
				<-release
			}
			return true
		}
		done := make(chan int, 1)
		go func() {
			done <- localReview(t.Context(), in, emit, sweepEvent{Report: &report}, nil, hygiene.Limits{})
		}()
		select {
		case code := <-done:
			if code != ExitRuntime || time.Since(at) < time.Hour {
				t.Fatalf("exit %d after %v", code, time.Since(at))
			}
		case <-time.After(time.Hour + time.Second):
			t.Fatal("blocked expiry notice stalled review")
		}
	})
}

func TestDiskSweepClosedStdout(t *testing.T) {
	if len(os.Args) == 4 && os.Args[2] == "--" {
		os.Exit(Main([]string{"disk-sweep", "--root", os.Args[3]}, os.Stdout, os.Stderr))
	}

	root := sweepFixture(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestDiskSweepClosedStdout$", "--", root)
	cmd.Stdout = writer
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != ExitRuntime {
		t.Fatalf("expected exit %d, got %v", ExitRuntime, err)
	}
}

func TestDiskSweepBlockedHelpAndUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want time.Duration
	}{
		{[]string{"--help"}, 10 * time.Second},
		{[]string{"--invalid"}, 10 * time.Second},
		{[]string{"--budget=1s", "--help"}, time.Second},
		{[]string{"--budget=1s"}, time.Second},
		{[]string{"--budget=2h"}, 10 * time.Second},
		{[]string{"--budget=1s", "--budget=0"}, 10 * time.Second},
		{[]string{"--budget=60s", "--budget"}, 10 * time.Second},
		{[]string{"--budget=60s", "-budget"}, 10 * time.Second},
		{[]string{"--budget=1s", "--depth", "--budget"}, time.Second},
		{[]string{"--budget=1s", "--invalid", "--budget"}, time.Second},
		{[]string{"--budget=+1s.5ms500µs", "--help"}, time.Second + time.Millisecond},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := blockedSweepWriter{make(chan struct{}), make(chan struct{})}
				defer close(w.release)
				start := time.Now()
				done := make(chan int, 1)
				go func() {
					done <- sweepCommand(context.Background(), tc.args, nil, w, w, nil)
				}()
				<-w.started
				select {
				case code := <-done:
					if code != ExitRuntime || time.Since(start) != tc.want {
						t.Fatalf("exit %d after %v", code, time.Since(start))
					}
				case <-time.After(tc.want + time.Second):
					t.Fatal("blocked output exceeded timeout")
				}
			})
		})
	}
}

func TestDiskSweepGlobals(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for _, args := range [][]string{
		{"--json", "disk-sweep", "--root=" + root},
		{"--no-color", "--policy", "disk-sweep", "--state-dir=" + root, "disk-sweep", "--root", root, "--json"},
		{"disk-sweep", "--policy=" + root, "--state-dir", root, "--no-color", "--json", "--root", root},
	} {
		var out, stderr bytes.Buffer
		if code := Main(args, &out, &stderr); code != ExitOK || !json.Valid(out.Bytes()) || stderr.Len() != 0 || strings.Contains(out.String(), root) {
			t.Errorf("%v: exit %d, invalid or private output", args, code)
		}
	}
	for _, args := range [][]string{
		{"--json", "disk-sweep", "--root=" + root, "--invalid"},
		{"--state-dir=relative", "disk-sweep", "--root=" + root},
		{"--policy", "disk-sweep", "--root=" + root},
		{"--review=false", "disk-sweep", "--root=" + root},
		{"--json=1", "disk-sweep", "--root=" + root},
		{"--unknown=" + root, "disk-sweep", "--root=" + root},
		{"--unknown=/private/path", "--root", root, "disk-sweep"},
		{"--unknown", "private-value", "--root", root, "disk-sweep"},
		{"--json", "disk-sweep", "--root=" + root, "--pressure=" + root},
	} {
		var out, stderr bytes.Buffer
		if code := Main(args, &out, &stderr); code != ExitUsage || out.Len() != 0 || stderr.String() != sweepHelp {
			t.Errorf("%v: exit %d, expected only fixed sweep usage", args, code)
		}
	}
	for _, args := range [][]string{{"--help", "disk-sweep"}, {"--json", "disk-sweep", "--help"}} {
		var out bytes.Buffer
		if Main(args, &out, io.Discard) != ExitOK || out.String() != sweepHelp {
			t.Errorf("%v: missing sweep help", args)
		}
	}
	for _, args := range [][]string{{"--version", "disk-sweep"}, {"disk-sweep", "--version"}, {"--policy", "disk-sweep", "--version"}} {
		var out bytes.Buffer
		if Main(args, &out, io.Discard) != ExitOK || !strings.HasPrefix(out.String(), "agent-reaper ") {
			t.Errorf("%v: missing version", args)
		}
	}
}

func TestDiskSweepParserPrivacy(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	// All permutations contain an invalid flag or value. A command name
	// can also be the separate value of a malformed prefix flag.
	check := func(args []string) {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := Main(args, &out, &stderr); code != ExitUsage || out.Len() != 0 || stderr.String() != sweepHelp {
			t.Errorf("%q: exit %d, expected only fixed sweep usage", args, code)
		}
	}
	for _, bad := range [][]string{
		{"--root=" + root}, {"--root", root},
		{"--verdict=" + root}, {"--only", root},
	} {
		for _, middle := range [][]string{{"--pressure", "status"}, {"version"}, {"private-command"}, {"--pressure", "scan"}} {
			for _, marker := range [][]string{{"disk-sweep"}, {"--policy", "disk-sweep"}, {"--policy=disk-sweep"}} {
				for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
					parts := [][]string{bad, middle, marker}
					var args []string
					for _, i := range order {
						args = append(args, parts[i]...)
					}
					check(args)
				}
			}
		}
	}
	check([]string{"--root=" + root, "--", "disk-sweep"})
	check([]string{root, "--policy", "disk-sweep"})
	check([]string{"version", "--policy", "disk-sweep", "--unknown"})
	check([]string{"timeline", "--incident=disk-sweep"})
	check([]string{"timeline-task", "--incident", "disk-sweep"})
	check([]string{"--policy=disk-sweep", "watch", "--timeline", "--task-file=relative"})
	check([]string{"watch", "--task-file", "disk-sweep", "--timeline"})
}

func TestDiskSweepUsagePrivacy(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for _, args := range [][]string{
		{"serve", "--policy=disk-sweep", "--listen", "INVALID"},
		{"--policy", "disk-sweep", "serve", "--listen=INVALID"},
		{"serve", "--allow-host", "INVALID", "--policy=disk-sweep"},
		{"serve", "--policy", "disk-sweep", "--allow-host=*.invalid"},
		{"serve", "--listen=disk-sweep"},
		{"serve", "--allow-host", "disk-sweep"},
		{"--policy=disk-sweep"},
		{"--", "disk-sweep"},
	} {
		if code, out, stderr := run(args...); code != ExitUsage || out != "" || stderr != sweepHelp {
			t.Errorf("%q: exit %d, expected only fixed sweep usage", args, code)
		}
	}
	for _, flag := range []string{"--listen", "--allow-host"} {
		if code, _, stderr := run("serve", flag, "INVALID"); code != ExitUsage || !strings.Contains(stderr, flag+" \"INVALID\"") {
			t.Errorf("ordinary %s diagnostic lost", flag)
		}
	}
	if code, _, _ := run("serve", "--policy=disk-sweep", "--listen", "invalid:0"); code != ExitRefused {
		t.Errorf("refused host: exit %d, want %d", code, ExitRefused)
	}
}

func TestDiskSweepSamplePrivacy(t *testing.T) {
	root := sweepFixture(t)
	withFake(t, nil, fmt.Errorf("unexpected collection"))
	if err := os.WriteFile("disk-sweep", []byte("version = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	defer checkSweepTree(t, filepath.Dir(root))()
	if code, out, stderr := run("explain", "42", "--policy=disk-sweep", "--sample=1ns"); code != ExitUsage || out != "" || stderr != sweepHelp {
		t.Errorf("invalid sample: exit %d, expected only fixed sweep usage", code)
	}
	if code, _, stderr := run("explain", "42", "--sample=1ns"); code != ExitUsage || !strings.Contains(stderr, "cannot resolve") {
		t.Error("ordinary sample diagnostic lost")
	}
}

func TestDiskSweepGlobalOtherCommand(t *testing.T) {
	var stderr bytes.Buffer
	if code := Main([]string{"version", "--policy", "other", "--unknown"}, io.Discard, &stderr); code != ExitUsage || !strings.Contains(stderr.String(), "unknown flag") {
		t.Fatal("ordinary parser error lost its diagnostic")
	}
}

func TestDiskSweepGlobalScanHelp(t *testing.T) {
	for _, args := range [][]string{
		{"--policy", "disk-sweep", "--all", "scan", "--help"},
		{"scan", "--policy=disk-sweep", "--help"},
		{"--all", "--policy", "disk-sweep", "scan", "--help"},
	} {
		var out, stderr bytes.Buffer
		if code := Main(args, &out, &stderr); code != ExitOK || out.String() != usage || stderr.Len() != 0 {
			t.Fatalf("expected scan help, got exit %d, stdout %q, stderr %q", code, out.String(), stderr.String())
		}
	}
}

func TestDiskSweepGlobalBlockedOutput(t *testing.T) {
	for _, flag := range []string{"--help", "--invalid", "--version"} {
		t.Run(flag, func(t *testing.T) {
			w := blockedSweepWriter{make(chan struct{}), make(chan struct{})}
			defer close(w.release)
			done := make(chan int, 1)
			go func() {
				done <- Main([]string{"--json", "disk-sweep", "--budget=20ms", flag}, w, w)
			}()
			select {
			case code := <-done:
				if code != ExitRuntime {
					t.Fatalf("exit %d", code)
				}
			case <-time.After(time.Second):
				t.Fatal("blocked output exceeded budget")
			}
		})
	}
}

func TestDiskSweepInvalidNumericFlags(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for _, flags := range [][]string{
		{"--interval=0"},
		{"--review", "--interval", "0s"},
		{"--entries=0", "--entries=10"},
		{"--entries", "10001", "--entries=10"},
		{"--depth=-1", "--depth=8"},
		{"--depth=8", "--depth=65", "--depth=16"},
		{"--count=0", "--count=1"},
		{"--count=1441", "--count=2", "--interval=1m"},
		{"--below-bytes=0", "--below-bytes=1"},
		{"--budget=9223372036854775808ns9223372036854775808ns1s"},
		{"--budget=1s-1s1s"},
		{"--budget=1s0"},
		{"--interval=9223372036854775807ns1ns", "--count=2"},
		{"--interval=9223372036854775808ns9223372036854775808ns1s", "--count=2"},
		{"--interval=9223372036854775808ns9223372036854775808ns1m", "--count=2"},
		{"--budget=0", "--budget=1s"},
		{"--budget", "61s", "--budget=10s"},
		{"--interval=0", "--interval=1m", "--count=2"},
		{"--interval=59s", "--interval=1m", "--count=2"},
	} {
		args := append([]string{"--root", root}, flags...)
		var out, stderr bytes.Buffer
		wait := func(context.Context, time.Duration) bool {
			t.Errorf("%v: unexpected wait", flags)
			return false
		}
		code := sweepCommand(t.Context(), args, strings.NewReader(""), &out, &stderr, wait)
		if code != ExitUsage || out.Len() != 0 || stderr.String() != sweepHelp {
			t.Errorf("%v: exit %d, expected only fixed usage", flags, code)
		}
	}
}

func TestDiskSweepDecimalLimits(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	wait := func(context.Context, time.Duration) bool { return true }
	for flag, over := range map[string]string{"--count": "01441", "--entries": "010001", "--depth": "065"} {
		for _, value := range []string{"010", "008", over, "0x8", "0o10", "0b10", "1_0"} {
			args := []string{"--root", root, flag, value}
			wantReports := 1
			if flag == "--count" {
				args = append(args, "--interval=1m")
				wantReports = 10
				if value == "008" {
					wantReports = 8
				}
			}
			var out, stderr bytes.Buffer
			code := sweepCommand(t.Context(), args, nil, &out, &stderr, wait)
			if value == "010" || value == "008" {
				if code != ExitOK || strings.Count(out.String(), "complete=true") != wantReports {
					t.Errorf("%s %s: exit %d, want %d complete reports", flag, value, code, wantReports)
				}
			} else if code != ExitUsage || out.Len() != 0 || stderr.String() != sweepHelp {
				t.Errorf("%s %s: exit %d, expected only fixed usage", flag, value, code)
			}
		}
	}
}

func TestDiskSweepDecimalThreshold(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	for _, tc := range []struct {
		value string
		exit  int
	}{
		{"00089", ExitOK},
		{"09223372036854775807", ExitOK},
		{"09223372036854775808", ExitUsage},
		{"0x10", ExitUsage},
		{"0o10", ExitUsage},
		{"1_000", ExitUsage},
	} {
		args := []string{"--root", root, "--below-bytes", tc.value}
		if code := runSweep(args, nil, io.Discard, io.Discard); code != tc.exit {
			t.Errorf("%q: exit %d, want %d", tc.value, code, tc.exit)
		}
	}
}

func TestDiskPeriodicCancelAtWakeup(t *testing.T) {
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	wait := func(context.Context, time.Duration) bool {
		cancel()
		return true // Timer and cancellation were ready together.
	}
	args := []string{"--root", root, "--interval", "1m", "--count", "2"}
	if code := sweepCommand(ctx, args, nil, &out, io.Discard, wait); code != ExitOK || strings.Count(out.String(), "complete=true") != 1 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
}

type partialSweepReply struct {
	cancel context.CancelFunc
	reads  int
}

func (r *partialSweepReply) Read(p []byte) (int, error) {
	r.reads++
	if r.reads > 1 {
		return 0, io.EOF
	}
	r.cancel()
	return copy(p, "approve "), nil
}

func TestDiskReviewCancelDuringPartialReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		in := &partialSweepReply{cancel: cancel}
		report := hygiene.Snapshot{Roots: []hygiene.Inventory{{At: time.Now(), Complete: true}}}
		emit := func(e sweepEvent) bool { return e.Stage == "preview" }
		code := localReview(ctx, in, emit, sweepEvent{Report: &report}, nil, hygiene.Limits{})
		synctest.Wait()
		if code != ExitRuntime || in.reads != 1 {
			t.Fatalf("exit %d, reads %d", code, in.reads)
		}
	})
}

func TestDiskSweepIncremental(t *testing.T) {
	d := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(d))()
	args := []string{"--root", d, "--json", "--incremental", "--entries", "2", "--dir-timeout", "1s", "--throttle", "1ms"}
	run := func(input string, code int, extra ...string) hygiene.SliceReport {
		t.Helper()
		var b bytes.Buffer
		got := sweepCommand(t.Context(), append(args, extra...), strings.NewReader(input), &b, &b, nil)
		if got != code || strings.Contains(b.String(), d) || strings.Contains(b.String(), "private-name") {
			t.Fatalf("%d %s", got, b.String())
		}
		var s hygiene.SliceReport
		if got == 0 && json.Unmarshal(b.Bytes(), &s) != nil {
			t.Fatal(b.String())
		}
		return s
	}
	a := run("", 0)
	if a.Roots[0].Complete || a.Checkpoint == "" {
		t.Fatal(a)
	}
	b := run(a.Checkpoint+"\n", 0, "--resume")
	if b.Roots[0].Complete || !b.Roots[0].History.Exhausted || b.Roots[0].History.Logical != 12 {
		t.Fatal(b)
	}
	for _, input := range []string{"", "private-name", a.Checkpoint + "x", strings.Repeat("x", hygiene.MaxCheckpoint+1)} {
		run(input, 2, "--resume")
	}
	run(a.Checkpoint, 2, "--resume", "--depth", "5")
	run("", 2, "--review")
	run("", 2, "--dir-timeout", "0s")
	run("", 2, "--pressure", "warning")
}

func TestDiskSweepIncrementalThrottledTurns(t *testing.T) {
	base := filepath.Dir(sweepFixture(t))
	args := []string{"--incremental", "--json", "--entries=1", "--throttle=1s"}
	const roots = 6
	for i := range roots {
		dir := filepath.Join(base, fmt.Sprint(i))
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/file", []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--root", dir)
	}
	defer checkSweepTree(t, base)()
	synctest.Test(t, func(t *testing.T) {
		token := ""
		for turn := range roots + 1 {
			var out bytes.Buffer
			start := time.Now()
			code := sweepCommand(t.Context(), args, strings.NewReader(token), &out, io.Discard, nil)
			var s hygiene.SliceReport
			if code != ExitOK || json.Unmarshal(out.Bytes(), &s) != nil || len(s.Roots) != roots || s.Checkpoint == "" {
				t.Fatalf("turn %d missing report, exit %d", turn, code)
			}
			for i, r := range s.Roots {
				if turn < roots && i == turn {
					if r.Attempted != 1 || r.Files != 1 || r.Pending != 1 || time.Since(start) < time.Second {
						t.Fatalf("turn %d measured %d files, %d timeouts", turn, r.Files, r.Timeouts)
					}
				} else if r.Attempted != 0 || r.Files != 0 {
					t.Fatalf("unexpected work on root %d in turn %d", i, turn)
				}
				if r.Skipped != 0 || turn == roots && (!r.History.Exhausted || r.History.Files != 1) {
					t.Fatalf("root %d lost progress in turn %d", i, turn)
				}
			}
			if turn == 0 {
				args = append(args, "--resume")
			}
			token = s.Checkpoint
		}
	})
}

func TestDiskSweepIncrementalInput(t *testing.T) {
	d := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(d))()
	args := []string{"--root", d, "--incremental", "--resume", "--json", "--budget=100ms"}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	var out bytes.Buffer
	if code := sweepCommand(t.Context(), args, reader, &out, io.Discard, nil); code != ExitRuntime || out.Len() != 0 {
		t.Fatalf("blocked input returned %d", code)
	}
	for _, flags := range [][]string{
		{"--resume", "--json"}, {"--incremental"}, {"--dir-timeout=1s"}, {"--throttle=1ms"},
		{"--incremental", "--json", "--throttle=2s", "--throttle=1ms"},
		{"--incremental", "--json", "--dir-timeout=61s"},
		{"--incremental", "--json", "--count=2", "--interval=1m"},
	} {
		if code := sweepCommand(t.Context(), append([]string{"--root", d}, flags...), strings.NewReader(""), &out, io.Discard, nil); code != ExitUsage || out.Len() != 0 {
			t.Fatalf("accepted %v", flags)
		}
	}
}

func TestDiskSweepIncrementalProcess(t *testing.T) {
	if len(os.Args) == 5 && os.Args[2] == "--" {
		args := []string{"--json", "disk-sweep", "--incremental", "--root", os.Args[3], "--entries=2"}
		if os.Args[4] == "resume" {
			args = append(args, "--resume")
		}
		os.Exit(Main(args, os.Stdout, os.Stderr))
	}
	root := sweepFixture(t)
	defer checkSweepTree(t, filepath.Dir(root))()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	token := ""
	for _, mode := range []string{"start", "resume"} {
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestDiskSweepIncrementalProcess$", "--", root, mode)
		cmd.Stdin = strings.NewReader(token + "\n")
		data, err := cmd.CombinedOutput()
		if err != nil || bytes.Contains(data, []byte(root)) || bytes.Contains(data, []byte("private-name")) {
			t.Fatalf("unexpected process output or exit %v", err)
		}
		var s hygiene.SliceReport
		if err := json.Unmarshal(data, &s); err != nil || len(s.Roots) != 1 || s.Checkpoint == "" {
			t.Fatal("missing checkpoint report", err)
		}
		token = s.Checkpoint
		r := s.Roots[0]
		if mode == "start" && (r.Pending == 0 || r.Entries != 2) || mode == "resume" && (r.Complete || r.History.Logical != 12 || !r.History.Exhausted || r.Entries != 1) {
			t.Fatal(r)
		}
	}
}
