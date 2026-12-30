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
)

func TestDiskSweep(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(d+"/private-name", []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{}, {"--root", d, "--entries", "10001"}, {"--root", d, "--interval", "1ms"}, {"--root", "private-name"}, {"--system", "--root", d}, {"--root", d, "--approve"}} {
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
func TestDiskReview(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{"approve", "wrong", "claim"} {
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
		go func() { defer send.Close(); fmt.Fprintf(send, "%s %s\nack %s\nclaim %s\n", reply, m.ID, m.ID, m.ID) }()
		var states []string
		for {
			var s sweepEvent
			if dec.Decode(&s) != nil {
				break
			}
			if s.Stage == "unresolved" && reply == "approve" && (s.Comparison == nil || s.Comparison.Verified || !s.Comparison.Comparable || s.Report == nil) {
				t.Fatal("false claim")
			}
			states = append(states, s.Stage)
		}
		code := <-done
		in.Close()
		if reply == "approve" {
			if code != 0 || strings.Join(states, ",") != "requested,acknowledged,completion-claimed,unresolved" {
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
