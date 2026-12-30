package cli

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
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

const defaultSweepBudget = 10 * time.Second

const sweepUsage = `disk-sweep (--root <absolute-dir> ... | --system) [--json]
      [--entries <n>] [--depth <n>] [--budget <dur>]
      [--below-bytes <n> | --pressure (warning | critical)]
      [--interval <dur> --count <n> | --review]
      [--incremental --json [--resume] [--dir-timeout <dur>] [--throttle <dur>]]
      --review requires one explicit --root and cannot be combined with --system.`

const sweepHelp = sweepUsage + `

  --incremental     one JSON slice, no review, pressure trigger or repetition
  --resume          read your own private checkpoint from stdin through EOF
  --dir-timeout 2s  incremental directory deadline (maximum 60s)
  --throttle D      incremental delay per new entry (maximum 1s)
  --entries 10000   new entries per slice or total ordinary traversal budget (1..10000)
  --depth 16        maximum depth (1..64)
  --budget 10s      time per scan and per inventory, help, version or usage write (maximum 60s)
  --pressure LEVEL  warning includes critical, critical selects only critical
  --below-bytes N   walk only where available bytes are below N (positive decimal N)
  --interval 1h --count 2   repeat in foreground (minimum 1m, maximum 1440 checks)
  --review          interactive local review of one root, once
All integer flags use decimal values, including those with leading zeros.
Each numeric or duration value must be valid, even on repeated flags.
Omit --interval for a single scan, including --review.
No owner contact, deletion, authenticated replies or incident closure.
`

type sweepEvent struct {
	ClaimedAt  time.Time           `json:"claimed_at,omitzero"`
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
	if !e.ClaimedAt.IsZero() {
		fmt.Fprintf(&b, "claimed_at %s\n", e.ClaimedAt.Format(time.RFC3339Nano))
	}
	if e.Report != nil {
		for i, r := range e.Report.Roots {
			fmt.Fprintf(&b, "root %d %s at %s complete=%t gaps=%v\n", i+1, r.Identity, r.At.Format(time.RFC3339Nano), r.Complete, r.Gaps)
			if r.CapacityKnown {
				fmt.Fprintf(&b, "capacity=%d used=%d available=%d bytes provisional=%s capacity_at=%s\n", r.Total, r.Used, r.Available, r.Tier, r.CapacityAt.Format(time.RFC3339Nano))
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

// Only dispatch a sweep in command position after valid global flags.
// Skip flag values even when they happen to be named disk-sweep.
func sweepArgs(args []string) ([]string, bool) {
	validPrefix := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "disk-sweep" {
			if !validPrefix {
				return nil, true // Fixed usage only. Never promote a misplaced --system.
			}
			return append(args[:i:i], args[i+1:]...), true
		}
		if arg == "--" || arg == "-" || !strings.HasPrefix(arg, "-") {
			return nil, false
		}
		name, _, inline := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "policy", "state-dir":
		case "json", "no-color", "help", "h", "version":
			validPrefix = validPrefix && !inline
		default:
			validPrefix = false
		}
		if valueFlags[name] && !inline {
			i++
		}
	}
	return nil, false
}

func runSweep(args []string, in io.Reader, out, errOut io.Writer) int {
	// Let stdout return EPIPE to the normal output error path instead of
	// terminating the process before it can return ExitRuntime.
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	defer signal.Stop(brokenPipe)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return sweepCommand(ctx, args, in, out, errOut, func(ctx context.Context, d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	})
}

// sweepDuration returns zero for invalid or nonpositive durations. Parse one
// component at a time because time.ParseDuration can wrap a compound sum
// before checking its range when two components each equal 1<<63 ns.
func sweepDuration(s string) time.Duration {
	const digits = "0123456789."
	s = strings.TrimPrefix(s, "+")
	var total time.Duration
	for s != "" {
		unit := strings.TrimLeft(s, digits)
		if unit == "" || len(unit) == len(s) {
			return 0
		}
		end := len(s)
		if i := strings.IndexAny(unit, digits); i >= 0 {
			end = len(s) - len(unit) + i
		}
		part, err := time.ParseDuration(s[:end])
		if err != nil || part > math.MaxInt64-total {
			return 0
		}
		total += part
		s = s[end:]
	}
	return total
}

func sweepCommand(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer, wait func(context.Context, time.Duration) bool) int {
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
	limits := hygiene.Limits{Depth: 16, Entries: hygiene.MaxSweepEntries, Budget: defaultSweepBudget}
	fs.Func("pressure", "", func(s string) error {
		if s != "warning" && s != "critical" {
			return fmt.Errorf("expected warning or critical")
		}
		limits.Pressure = s
		return nil
	})
	// flag.IntVar interprets leading zeros as octal.
	decimal := func(name string, dst *int, max int) {
		fs.Func(name, "", func(s string) error {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > max {
				return fmt.Errorf("expected integer in 1..%d", max)
			}
			*dst = n
			return nil
		})
	}
	count := 1
	decimal("count", &count, 1440)
	decimal("depth", &limits.Depth, hygiene.MaxSweepDepth)
	decimal("entries", &limits.Entries, hygiene.MaxSweepEntries)
	fs.Func("budget", "", func(s string) error {
		d := sweepDuration(s)
		if d <= 0 || d > hygiene.MaxSweepBudget {
			limits.Budget = defaultSweepBudget // Bound usage output even after an earlier valid budget.
			return fmt.Errorf("invalid budget")
		}
		limits.Budget = d
		return nil
	})
	var interval time.Duration
	fs.Func("interval", "", func(s string) error {
		d := sweepDuration(s)
		if d < time.Minute {
			return fmt.Errorf("expected interval of at least one minute")
		}
		interval = d
		return nil
	})
	fs.Func("below-bytes", "", func(s string) error {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("expected positive bytes")
		}
		limits.BelowBytes = n
		return nil
	})
	incremental := fs.Bool("incremental", false, "")
	resume := fs.Bool("resume", false, "")
	var opts hygiene.SliceOptions
	duration := func(name string, dst *time.Duration, max time.Duration) {
		fs.Func(name, "", func(s string) error {
			d := sweepDuration(s)
			if d <= 0 || d > max {
				return fmt.Errorf("invalid duration")
			}
			*dst = d
			return nil
		})
	}
	duration("dir-timeout", &opts.DirectoryTimeout, hygiene.MaxSweepBudget)
	duration("throttle", &opts.Throttle, time.Second)
	system := fs.Bool("system", false, "")
	machine := fs.Bool("json", false, "")
	fs.Bool("no-color", false, "")
	// Sweep uses neither policy nor persistent state. Validate syntax only.
	fs.Func("policy", "", func(path string) error {
		if path == "" {
			return fmt.Errorf("missing policy path")
		}
		return nil
	})
	fs.Func("state-dir", "", func(path string) error {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("invalid state directory")
		}
		return nil
	})
	version := fs.Bool("version", false, "")
	review := fs.Bool("review", false, "")
	writeText := func(w io.Writer, text string, code int) int {
		writeCtx, cancel := context.WithTimeout(ctx, limits.Budget)
		defer cancel()
		if !writeSweep(writeCtx, func() bool {
			_, err := fmt.Fprint(w, text)
			return err == nil
		}) {
			return ExitRuntime
		}
		return code
	}
	err := fs.Parse(args)
	// flag skips the callback for a missing argument. Match its diagnostic
	// because a trailing "--budget" can also be another flag's value.
	if err != nil && err.Error() == "flag needs an argument: -budget" {
		limits.Budget = defaultSweepBudget
	}
	if err == flag.ErrHelp {
		return writeText(out, sweepHelp, ExitOK)
	}
	if err == nil && fs.NArg() == 0 && *version {
		return writeText(out, versionText(), ExitOK)
	}
	if !*incremental && (*resume || opts.DirectoryTimeout != 0 || opts.Throttle != 0) ||
		*incremental && (!*machine || *review || count != 1 || limits.Pressure != "" || limits.BelowBytes != 0) ||
		err != nil || fs.NArg() != 0 || !limits.Valid() || *system == (len(roots) > 0) ||
		(count > 1) != (interval > 0) ||
		*review && (count != 1 || len(roots) != 1) {
		return writeText(errOut, sweepHelp, ExitUsage)
	}
	if *system {
		roots = []string{"/"}
		if runtime.GOOS == "darwin" {
			roots = []string{"/System/Volumes/Data", "/"}
		}
	}
	if *incremental {
		opts.Limits, opts.System = limits, *system
		if opts.DirectoryTimeout == 0 {
			opts.DirectoryTimeout = 2 * time.Second
		}
		var token string
		if *resume {
			if in == nil {
				return writeText(errOut, sweepHelp, ExitUsage)
			}
			readCtx, cancel := context.WithTimeout(ctx, limits.Budget)
			defer cancel()
			data := make(chan string, 1)
			go func() {
				b, err := io.ReadAll(io.LimitReader(sweepInput{readCtx, in}, hygiene.MaxCheckpoint+1))
				if err != nil || len(b) > hygiene.MaxCheckpoint {
					data <- ""
					return
				}
				data <- strings.TrimSuffix(string(b), "\n")
			}()
			select {
			case token = <-data:
				if readCtx.Err() != nil {
					return ExitRuntime
				}
				if token == "" {
					return writeText(errOut, sweepHelp, ExitUsage)
				}
			case <-readCtx.Done():
				return ExitRuntime
			}
		}
		report, err := hygiene.Incremental(ctx, roots, opts, token)
		if err != nil {
			return writeText(errOut, sweepHelp, ExitUsage)
		}
		writeCtx, cancel := context.WithTimeout(ctx, limits.Budget)
		defer cancel()
		if !writeSweep(writeCtx, func() bool { return json.NewEncoder(out).Encode(report) == nil }) || report.TimedOut {
			return ExitRuntime
		}
		return ExitOK
	}
	emit := func(e sweepEvent) bool {
		if *machine {
			return json.NewEncoder(out).Encode(e) == nil
		}
		_, err := fmt.Fprintln(out, e)
		return err == nil
	}
	for i := 0; i < count; i++ {
		if i > 0 && (!wait(ctx, interval) || ctx.Err() != nil) {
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
			code := localReview(ctx, in, emit, e, pin, limits)
			if err := pin.Close(); err != nil {
				return ExitRuntime
			}
			return code
		}
		writeCtx, cancel := context.WithTimeout(ctx, limits.Budget)
		ok := writeSweep(writeCtx, func() bool { return emit(e) })
		cancel()
		if !ok {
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

// A Writer cannot always be interrupted. On cancellation the command exits
// without starting another write, even if this one is still blocked.
func writeSweep(ctx context.Context, write func() bool) bool {
	if ctx.Err() != nil {
		return false
	}
	done := make(chan bool, 1)
	go func() { done <- ctx.Err() == nil && write() }()
	select {
	case ok := <-done:
		return ok && ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// ReadSlice can refill its buffer several times for a single reply.
// Check cancellation before each underlying read, including after a stall.
type sweepInput struct {
	ctx context.Context
	in  io.Reader
}

func (r sweepInput) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(p)
}

// localReview has no transport. Its input belongs to the local operator and
// never enters the authenticated Request.Accept state machine.
func localReview(parent context.Context, in io.Reader, emit func(sweepEvent) bool, e sweepEvent, pin *hygiene.ReviewRoot, l hygiene.Limits) int {
	before := e.Report.Roots[0]
	deadline := before.At.Add(time.Hour)
	ctx, cancel := context.WithDeadline(parent, deadline)
	defer cancel()
	send := func(event sweepEvent) bool {
		return writeSweep(ctx, func() bool { return emit(event) })
	}
	payload, _ := json.Marshal(e.Report)
	id := fmt.Sprintf("%x", sha256.Sum256(payload))
	e.ID = id
	e.Deadline = &deadline
	e.Stage = "preview"
	e.Action += " Type approve " + id + " to request local review."
	if !send(e) {
		return ExitRuntime
	}
	reader := bufio.NewReaderSize(sweepInput{ctx, in}, 256)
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
		received := time.Now().UTC()
		if ctx.Err() == context.DeadlineExceeded || !received.Before(deadline) {
			event.Stage = "unresolved"
			event.Action = "Response deadline expired. Recheck pressure and review locally."
			// The response window is closed. Bound the final notice separately.
			notice, stop := context.WithTimeout(parent, 100*time.Millisecond)
			writeSweep(notice, func() bool { return emit(event) })
			stop()
			return ExitRuntime
		}
		if ctx.Err() != nil || line != step.input+" "+id {
			event.Stage = "unresolved"
			event.Action = "Invalid or interrupted response. Recheck pressure and review locally."
			if ctx.Err() == nil && line == "refuse "+id {
				event.Stage = "refused"
				event.Action = "Local review refused. Recheck pressure and review locally."
			}
			if !send(event) {
				return ExitRuntime
			}
			return ExitRefused
		}
		event.Stage = step.stage
		event.Action = step.action
		if step.input == "claim" {
			event.ClaimedAt = received
		} else {
			event.Action += id + " or refuse " + id + "."
		}
		if !send(event) {
			return ExitRuntime
		}
	}
	after := pin.Remeasure(ctx, l)
	comparison := hygiene.Compare(before, after.Roots[0], event.ClaimedAt)
	event.Report = &after
	event.Comparison = &comparison
	event.Stage = "unresolved"
	event.Action = "Unverified. Moves, open files, snapshots, shared extents and concurrent writes can distort results. Recheck disk-preview. No incident closed."
	if !send(event) {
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
