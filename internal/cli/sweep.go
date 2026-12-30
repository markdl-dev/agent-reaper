package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
)

const sweepHelp = `disk-sweep (--root ABSOLUTE_DIRECTORY ... | --system) [--json]
  --entries 10000   total traversal budget (1..10000)
  --depth 16        maximum depth (1..64)
  --budget 10s      time per scan (maximum 60s)
  --pressure LEVEL  walk on F03 default warning or critical pressure
  --below-bytes N   walk only where available bytes are below N (N > 0)
  --interval 1h --count 2   repeat in foreground (minimum 1m, maximum 1440 checks)
  --review          interactive local review of one root, once
No owner contact, deletion, authenticated replies or incident closure.
`

type sweepEvent struct {
	Stage      string              `json:"stage"`
	ID         string              `json:"id,omitempty"`
	Deadline   *time.Time          `json:"deadline,omitempty"`
	Report     *hygiene.Snapshot   `json:"report,omitempty"`
	Comparison *hygiene.Comparison `json:"comparison,omitempty"`
	Action     string              `json:"action"`
}

func (e sweepEvent) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", e.Stage, e.ID)
	if e.Deadline != nil {
		fmt.Fprintf(&b, "deadline %s\n", e.Deadline.Format(time.RFC3339))
	}
	if e.Report != nil {
		for i, r := range e.Report.Roots {
			fmt.Fprintf(&b, "root %d %s at %s complete=%t gaps=%v\n", i+1, r.Identity, r.At.Format(time.RFC3339), r.Complete, r.Gaps)
			if r.CapacityKnown {
				fmt.Fprintf(&b, "capacity=%d used=%d available=%d bytes provisional=%s\n", r.Total, r.Used, r.Available, r.Tier)
			} else {
				b.WriteString("capacity unavailable\n")
			}
			fmt.Fprintf(&b, "entries=%d files=%d logical=%d allocated=%d bytes groups=%v\n", r.Entries, r.Files, r.Logical, r.Allocated, r.Groups)
			for _, x := range r.Largest {
				a := x.Attribution
				fmt.Fprintf(&b, "  %s %s allocated=%d logical=%d agent=%s project=%s session=%s confidence=%s (%s)\n", x.ID, x.Group, x.Allocated, x.Logical, a.Agent, a.Project, a.Session, a.Confidence, a.Evidence)
			}
			fmt.Fprintln(&b, r.Advice)
		}
	}
	if c := e.Comparison; c != nil {
		if c.Comparable {
			fmt.Fprintf(&b, "allocated change=%+d available change=%+d bytes\n", c.AllocationDelta, c.FreeDelta)
		}
		fmt.Fprintln(&b, c.Finding, "Provisional pressure", c.Pressure)
	}
	b.WriteString(e.Action)
	return b.String()
}

func runSweep(args []string, in io.Reader, out, errOut io.Writer) int {
	return sweepCommand(args, in, out, errOut, func(ctx context.Context, d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	})
}
func sweepCommand(args []string, in io.Reader, out, errOut io.Writer, wait func(context.Context, time.Duration) bool) int {
	fs := flag.NewFlagSet("disk-sweep", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var roots []string
	fs.Func("root", "", func(s string) error {
		if !filepath.IsAbs(s) || filepath.Clean(s) != s || len(s) > 4096 || len(roots) >= 16 {
			return fmt.Errorf("invalid root")
		}
		roots = append(roots, s)
		return nil
	})
	var limits hygiene.Limits
	fs.Func("pressure", "", func(s string) error {
		if s == "" {
			return fmt.Errorf("expected pressure level")
		}
		limits.Pressure = s
		return nil
	})
	fs.IntVar(&limits.Depth, "depth", 16, "")
	fs.IntVar(&limits.Entries, "entries", 10000, "")
	fs.DurationVar(&limits.Budget, "budget", 10*time.Second, "")
	fs.Func("below-bytes", "", func(s string) error {
		n, err := strconv.ParseInt(s, 0, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("expected positive bytes")
		}
		limits.BelowBytes = n
		return nil
	})
	system := fs.Bool("system", false, "")
	machine := fs.Bool("json", false, "")
	review := fs.Bool("review", false, "")
	interval := fs.Duration("interval", 0, "")
	count := fs.Int("count", 1, "")
	err := fs.Parse(args)
	if err == flag.ErrHelp {
		fmt.Fprint(out, sweepHelp)
		return ExitOK
	}
	if err != nil || fs.NArg() != 0 || !limits.Valid() || *system == (len(roots) > 0) || *count < 1 || *count > 1440 ||
		(*interval != 0 && *interval < time.Minute) || (*count > 1) != (*interval > 0) ||
		*review && (*count != 1 || len(roots) != 1) {
		fmt.Fprint(errOut, sweepHelp)
		return ExitUsage
	}
	if *system {
		roots = []string{"/"}
		if runtime.GOOS == "darwin" {
			roots = []string{"/System/Volumes/Data", "/"}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	emit := func(e sweepEvent) bool {
		if *machine {
			return json.NewEncoder(out).Encode(e) == nil
		}
		_, err := fmt.Fprintln(out, e)
		return err == nil
	}
	for i := 0; i < *count; i++ {
		if i > 0 && !wait(ctx, *interval) {
			return ExitOK
		}
		var s hygiene.Snapshot
		var pin *hygiene.ReviewRoot
		if *review {
			s, pin = hygiene.BeginReview(ctx, roots[0], limits)
		} else {
			s = hygiene.Sweep(ctx, roots, limits)
		}
		e := sweepEvent{Stage: "inventory", Report: &s, Action: "Operator only. F05/F06 safety, F09 attribution and F08 delivery unavailable. No cleanup authorized."}
		if pin != nil {
			defer pin.Close()
			return localReview(ctx, in, emit, e, pin, limits)
		}
		if !emit(e) {
			return ExitRuntime
		}
		if s.TimedOut {
			return ExitRuntime
		}
		if *review {
			return ExitRefused
		}
	}
	return ExitOK
}

// localReview has no transport. Its input belongs to the local operator and
// never enters the authenticated Request.Accept state machine.
func localReview(ctx context.Context, in io.Reader, emit func(sweepEvent) bool, e sweepEvent, pin *hygiene.ReviewRoot, l hygiene.Limits) int {
	before := e.Report.Roots[0]
	deadline := before.At.Add(time.Hour)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	payload, _ := json.Marshal(e.Report)
	id := fmt.Sprintf("%x", sha256.Sum256(payload))
	e.ID = id
	e.Deadline = &deadline
	e.Stage = "preview"
	e.Action += " Type approve " + id + " to request local review."
	if !emit(e) {
		return ExitRuntime
	}
	reader := bufio.NewReaderSize(in, 256)
	event := sweepEvent{ID: id, Deadline: &deadline}
	for _, step := range []struct{ input, stage, action string }{
		{"approve", "requested", "Local operator: review usage and preserve work. Type ack "},
		{"ack", "acknowledged", "To report completion and independently remeasure, type claim "},
		{"claim", "completion-claimed", "Remeasuring locally."},
	} {
		input := make(chan string, 1)
		go func() {
			line, err := reader.ReadSlice('\n')
			if err != nil {
				input <- ""
				return
			}
			input <- strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
		}()
		var line string
		select {
		case line = <-input:
		case <-ctx.Done():
		}
		if ctx.Err() == context.DeadlineExceeded || !time.Now().Before(deadline) {
			event.Stage = "unresolved"
			event.Action = "Response deadline expired. Recheck pressure and review locally."
			emit(event)
			return ExitRuntime
		}
		if ctx.Err() != nil || line != step.input+" "+id {
			event.Stage = "unresolved"
			event.Action = "Invalid or interrupted response. Recheck pressure and review locally."
			if ctx.Err() == nil && line == "refuse "+id {
				event.Stage = "refused"
				event.Action = "Local review refused. Recheck pressure and review locally."
			}
			if !emit(event) {
				return ExitRuntime
			}
			return ExitRefused
		}
		event.Stage = step.stage
		event.Action = step.action
		if step.input != "claim" {
			event.Action += id + " or refuse " + id + "."
		}
		if !emit(event) {
			return ExitRuntime
		}
	}
	after := pin.Remeasure(ctx, l)
	comparison := hygiene.Compare(before, after.Roots[0])
	event.Report = &after
	event.Comparison = &comparison
	event.Stage = "unresolved"
	event.Action = "Unverified. Moves, open files, snapshots, shared extents and concurrent writes can distort results. Recheck disk-preview. No incident closed."
	if !emit(event) {
		return ExitRuntime
	}
	if after.TimedOut {
		return ExitRuntime
	}
	if !comparison.Comparable {
		return ExitRefused
	}
	return ExitOK
}
