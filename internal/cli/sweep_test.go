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
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
)

func TestDiskSweepEmptyPressure(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"--pressure="}, {"--pressure=warning", "--pressure="}, {"--pressure=", "--below-bytes=1"}} {
		var out bytes.Buffer
		args := append([]string{"--root", d, "--json"}, flags...)
		if code := runSweep(args, nil, &out, io.Discard); code != ExitUsage || out.Len() != 0 {
			t.Errorf("%v: exit %d, wrote %d bytes", flags, code, out.Len())
		}
	}
}

func TestDiskSweep(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(d+"/private-name", []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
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
	}
	if files, err := os.ReadDir(d); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestDiskReviewWrongID(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	limits := hygiene.Limits{Entries: 10, Depth: 3, Budget: time.Second}
	preview := hygiene.Sweep(t.Context(), []string{d}, limits)
	if !preview.Roots[0].Complete {
		t.Fatal("incomplete fixture preview")
	}
	for _, tc := range []struct{ verb, stages string }{
		{"approve", "preview,unresolved"},
		{"ack", "preview,requested,unresolved"},
		{"claim", "preview,requested,acknowledged,unresolved"},
	} {
		t.Run(tc.verb, func(t *testing.T) {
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
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	d = filepath.Join(d, "root")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{"approve", "wrong", "claim", "replace"} {
		in, send := io.Pipe()
		out, read := io.Pipe()
		done := make(chan int, 1)
		go func() {
			done <- runSweep([]string{"--root", d, "--review", "--json"}, in, read, io.Discard)
			read.Close()
		}()
		var m struct{ ID string }
		dec := json.NewDecoder(out)
		if err := dec.Decode(&m); err != nil || m.ID == "" {
			t.Fatal(m, err)
		}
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
		}
		go func() { defer send.Close(); fmt.Fprintf(send, "%s %s\nack %s\nclaim %s\n", verb, m.ID, m.ID, m.ID) }()
		var states []string
		for {
			var s sweepEvent
			if dec.Decode(&s) != nil {
				break
			}
			if s.Stage == "unresolved" && reply == "approve" && (s.Comparison == nil || s.Comparison.Verified || !s.Comparison.Comparable || s.Report == nil) {
				t.Fatal("false claim")
			}
			if reply == "replace" && s.Stage == "unresolved" {
				r := s.Report.Roots[0]
				if s.Comparison.Comparable || r.Complete || r.Entries != 0 || r.CapacityKnown || r.Identity != "" || r.Gaps["changed"] == 0 {
					t.Errorf("replacement observed: %+v", r)
				}
			}
			states = append(states, s.Stage)
		}
		code := <-done
		in.Close()
		if reply == "approve" || reply == "replace" {
			want := ExitOK
			if reply == "replace" {
				want = ExitRefused
			}
			if code != want || strings.Join(states, ",") != "requested,acknowledged,completion-claimed,unresolved" {
				t.Fatal(code, states)
			}
		} else if code != ExitRefused {
			t.Fatal(code)
		}
	}
}

func TestDiskPeriodic(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	calls := 0
	wait := func(ctx context.Context, d time.Duration) bool { calls++; return d == time.Minute }
	if sweepCommand([]string{"--root", d, "--interval", "1m", "--count", "3"}, nil, &b, &b, wait) != 0 || calls != 2 || strings.Count(b.String(), "complete=true") != 3 {
		t.Fatal(b.String())
	}
	if err = os.Symlink(d, d+"/link"); err != nil {
		t.Fatal(err)
	}
	if runSweep([]string{"--root", d, "--review"}, nil, &b, &b) != ExitRefused {
		t.Fatal(b.String())
	}
}
