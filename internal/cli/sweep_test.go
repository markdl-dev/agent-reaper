package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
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

func TestDiskSweepEmptyPressure(t *testing.T) {
	d := sweepFixture(t)
	check := checkSweepTree(t, filepath.Dir(d))
	defer check()
	for _, flags := range [][]string{{"--pressure="}, {"--pressure=warning", "--pressure="}, {"--pressure=", "--below-bytes=1"}} {
		var out bytes.Buffer
		args := append([]string{"--root", d, "--json"}, flags...)
		if code := runSweep(args, nil, &out, io.Discard); code != ExitUsage || out.Len() != 0 {
			t.Errorf("%v: exit %d, wrote %d bytes", flags, code, out.Len())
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
	for _, n := range []string{"1", "9223372036854775807"} {
		var b bytes.Buffer
		if Main([]string{"disk-sweep", "--root", d, "--json", "--below-bytes", n}, &b, &b) != 0 || !json.Valid(b.Bytes()) || strings.Contains(b.String(), "private-name") || strings.Contains(b.String(), d) || strings.Contains(b.String(), "largest") != (len(n) > 1) {
			t.Fatal(b.String())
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
					}
					if _, err := fmt.Fprintln(send, next, m.ID); err != nil {
						t.Fatal(err)
					}
				case "unresolved":
					if reply == "approve" || reply == "replace" {
						checkRemeasurement(t, s, reply == "replace")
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
	if sweepCommand([]string{"--root", d, "--interval", "1m", "--count", "3"}, nil, &b, &b, wait) != 0 || calls != 2 || strings.Count(b.String(), "complete=true") != 3 {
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
						t.Fatalf("wrong deadline at %s: %v", e.Stage, e.Deadline)
					}
					if e.Stage == "unresolved" {
						if last != stage || e.Report != nil || e.Comparison != nil {
							t.Fatalf("unexpected expiry after %s: %+v", last, e)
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
