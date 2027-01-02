// Package cli implements the agent-reaper command line (contracts/cli.md).
// No command signals a process; plan writes only its own state files.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/doctor"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/redact"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
	"github.com/markdl-dev/agent-reaper/internal/timeline"
)

// Build metadata, set at build time with -ldflags; Commit and BuildDate fall
// back to the Go build info's VCS stamp when not set.
var (
	Version   = "dev"
	Commit    = ""
	BuildDate = ""
)

func buildInfo() (commit, date string) {
	commit, date = Commit, BuildDate
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, s := range bi.Settings {
			switch {
			case s.Key == "vcs.revision" && commit == "":
				commit = s.Value
			case s.Key == "vcs.time" && date == "":
				date = s.Value
			}
		}
	}
	if commit == "" {
		commit = "unknown"
	}
	if date == "" {
		date = "unknown"
	}
	return commit, date
}

func versionText() string {
	commit, date := buildInfo()
	return fmt.Sprintf("agent-reaper %s commit %s built %s (%s/%s)\n", Version, commit, date, runtime.GOOS, runtime.GOARCH)
}

// Exit codes.
const (
	ExitOK       = 0
	ExitRuntime  = 1
	ExitUsage    = 2
	ExitNotFound = 3
	ExitPolicy   = 4
	ExitRefused  = 5 // plan or authorization refused; capability unavailable
	ExitBusy     = 6 // the state lock is held by another command
	ExitLedger   = 7 // audit ledger damaged or a record could not be stored durably
)

const usage = `agent-reaper — observe AI agent processes and explain what is safe to reclaim.

Usage:
  agent-reaper scan [--all] [--sample <dur>] [--verdict <v>[,<v>...]] [--json]
  agent-reaper explain <pid> [--sample <dur>] [--json]
  agent-reaper doctor [--json]
  agent-reaper status [--json]
  agent-reaper disk-preview [--json]
  agent-reaper ` + sweepUsage + `
  agent-reaper watch [--interval <dur>] [--count <n>] [--timeline [--task-file <absolute>]] [--json]
  agent-reaper timeline [--incident <alert-id>] [--json]
  agent-reaper timeline-task
  agent-reaper plan [--only <pid>[,<pid>...]] [--runaway <pid>[,<pid>...]] [--json]
  agent-reaper plan --escalate <plan-id> [--json]
  agent-reaper plan list [--json]
  agent-reaper plan show <plan-id> [--json]
  agent-reaper apply <plan-id> --digest <digest> [--json]
  agent-reaper audit [--plan <plan-id>] [--since <RFC3339>] [--until <RFC3339>] [--outcome <o>[,<o>...]] [--json]
  agent-reaper serve [--listen <ip:port>] [--allow-host <name>]...
  agent-reaper version

Global flags:
  --policy <path>   policy file (default: $XDG_CONFIG_HOME/agent-reaper/policy.toml or ~/.config/agent-reaper/policy.toml)
  --state-dir <dir> private state directory (default: ~/Library/Application Support/agent-reaper on macOS,
                    $XDG_STATE_HOME/agent-reaper or ~/.local/state/agent-reaper elsewhere)
  --json            machine-readable output
  --no-color        plain output (output is always plain in this version)

Only apply signals processes, and only the revalidated members of one previewed plan
authorized by its id and full digest: a cleanup plan gets graceful stop requests (SIGTERM);
forced termination (SIGKILL) happens only when applying a separately created and authorized
escalation plan (plan --escalate) for survivors. scan,
explain, doctor, status, disk-preview, disk-sweep, plan list, plan show and audit change nothing; plan writes only its own
plan file and audit records; watch maintains its own monitoring history and, with --timeline,
a bounded local SQLite timeline. timeline and timeline-task are read-only. Cleanup categories default to report mode (see the [cleanup] policy).
serve (foreground) starts a read-only dashboard on loopback (default 127.0.0.1:7341) or this
host's own Tailscale address; it writes only its one-time login token file in the state
directory, prints that file's path (never the token) and offers no actions.
`

// Collector is replaceable in tests.
var newCollector = proc.NewCollector

type options struct {
	diagnostics cliDiagnostics

	timeline   bool
	taskFile   string
	incident   string
	cmd        string
	positional []string
	policy     string
	policySet  bool
	json       bool
	all        bool
	sample     *time.Duration
	verdicts   []string
	only       []int
	runaway    []int
	stateDir   string
	planFilter string
	since      *time.Time
	until      *time.Time
	outcomes   []string
	digest     string
	escalate   string
	listen     string
	allowHosts []string
	serve      *serveArgs // validated --listen/--allow-host
	interval   *time.Duration
	count      int
	help       bool
	version    bool
	set        map[string]bool // flags given on the command line
	policyErr  error           // default policy path could not be resolved (doctor only)
}

// commandFlags lists the flags each command accepts besides --help.
var commandFlags = map[string]map[string]bool{
	"scan":          {"policy": true, "json": true, "no-color": true, "all": true, "sample": true, "verdict": true},
	"explain":       {"policy": true, "json": true, "no-color": true, "sample": true},
	"doctor":        {"policy": true, "json": true, "no-color": true, "state-dir": true},
	"plan":          {"policy": true, "json": true, "no-color": true, "only": true, "runaway": true, "state-dir": true, "escalate": true},
	"audit":         {"json": true, "no-color": true, "plan": true, "since": true, "until": true, "outcome": true, "state-dir": true},
	"apply":         {"policy": true, "json": true, "no-color": true, "digest": true, "state-dir": true},
	"disk-preview":  {"policy": true, "json": true, "no-color": true, "state-dir": true},
	"status":        {"policy": true, "json": true, "no-color": true, "state-dir": true},
	"watch":         {"policy": true, "json": true, "no-color": true, "state-dir": true, "interval": true, "count": true, "timeline": true, "task-file": true},
	"timeline":      {"json": true, "state-dir": true, "incident": true, "no-color": true},
	"timeline-task": {},
	"serve":         {"policy": true, "no-color": true, "state-dir": true, "listen": true, "allow-host": true},
	"version":       {},
	"help":          {},
}

var valueFlags = map[string]bool{"task-file": true, "incident": true, "policy": true, "sample": true, "verdict": true, "only": true, "runaway": true,
	"state-dir": true, "plan": true, "since": true, "until": true, "outcome": true, "digest": true, "escalate": true,
	"interval": true, "count": true, "listen": true, "allow-host": true}
var boolFlags = map[string]bool{"timeline": true, "json": true, "no-color": true, "all": true, "help": true, "h": true, "version": true}

func splitFlag(arg string) (name, value string, inline bool) {
	return strings.Cut(strings.TrimLeft(arg, "-"), "=")
}

func parse(args []string) (*options, error) {
	o := &options{set: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			o.positional = append(o.positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			if o.cmd == "" {
				o.cmd = a
			} else {
				o.positional = append(o.positional, a)
			}
			continue
		}
		name, val, hasVal := splitFlag(a)
		o.set[name] = true
		switch {
		case valueFlags[name]:
			if !hasVal {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag --%s needs a value", name)
				}
				i++
				val = args[i]
			}
			switch name {
			case "policy":
				if val == "" {
					return nil, errors.New("--policy needs a path")
				}
				o.policy, o.policySet = val, true
			case "sample":
				d, err := time.ParseDuration(val)
				if err != nil || d < policy.MinWindow || d > policy.MaxWindow {
					return nil, fmt.Errorf("--sample must be a duration between 0s and %s", policy.MaxWindow)
				}
				o.sample = &d
			case "verdict":
				for _, v := range strings.Split(val, ",") {
					v = strings.TrimSpace(v)
					if !contains(taxonomy.AllVerdicts, v) {
						return nil, fmt.Errorf("unknown verdict %q (want one of %s)", v, strings.Join(taxonomy.AllVerdicts, ", "))
					}
					o.verdicts = append(o.verdicts, v)
				}
			case "only", "runaway":
				pids, err := parsePIDList(name, val)
				if err != nil {
					return nil, err
				}
				if name == "only" {
					o.only = append(o.only, pids...)
				} else {
					o.runaway = append(o.runaway, pids...)
				}
			case "state-dir":
				if val == "" || !strings.HasPrefix(val, "/") {
					return nil, errors.New("--state-dir needs an absolute path")
				}
				o.stateDir = val
			case "listen":
				o.listen = val
			case "allow-host":
				o.allowHosts = append(o.allowHosts, val)
			case "plan":
				o.planFilter = val
			case "escalate":
				if val == "" {
					return nil, errors.New("--escalate needs a plan id")
				}
				o.escalate = val
			case "digest":
				o.digest = val // empty or missing digests are refused (and recorded) by apply
			case "incident":
				if !timeline.ValidID(val) {
					return nil, errors.New("--incident needs a rapid loss ID")
				}
				o.incident = val
			case "task-file":
				if !strings.HasPrefix(val, "/") || len(val) > 4096 {
					return nil, errors.New("--task-file needs an absolute path")
				}
				o.taskFile = val
			case "interval":
				d, err := time.ParseDuration(val)
				if err != nil || d < 10*time.Second || d > time.Hour {
					return nil, errors.New("--interval must be a duration between 10s and 1h")
				}
				o.interval = &d
			case "count":
				n, err := strconv.Atoi(val)
				if err != nil || n < 1 || n > 1000000 {
					return nil, errors.New("--count must be between 1 and 1000000")
				}
				o.count = n
			case "since", "until":
				t, err := time.Parse(time.RFC3339, val)
				if err != nil {
					return nil, fmt.Errorf("--%s must be an RFC 3339 time", name)
				}
				if name == "since" {
					o.since = &t
				} else {
					o.until = &t
				}
			case "outcome":
				for _, v := range strings.Split(val, ",") {
					v = strings.TrimSpace(v)
					if !audit.ValidOutcome(v) {
						return nil, fmt.Errorf("unknown outcome %q (want one of %s)", v, strings.Join(audit.AllOutcomes, ", "))
					}
					o.outcomes = append(o.outcomes, v)
				}
			}
		case boolFlags[name]:
			if hasVal {
				return nil, fmt.Errorf("flag --%s does not take a value", name)
			}
			switch name {
			case "timeline":
				o.timeline = true
			case "json":
				o.json = true
			case "all":
				o.all = true
			case "help", "h":
				o.help = true
			case "version":
				o.version = true
			}
		default:
			return nil, fmt.Errorf("unknown flag %s", a)
		}
	}
	return o, nil
}

// parsePIDList parses a comma-separated list of positive pids.
func parsePIDList(flag, val string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(val, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n <= 1 {
			return nil, fmt.Errorf("--%s needs positive process ids greater than 1, got %q", flag, f)
		}
		out = append(out, n)
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Main runs the CLI and returns the exit code.
func Main(args []string, stdout, stderr io.Writer) int {
	if sweep, ok := sweepArgs(args); ok {
		return runSweep(sweep, os.Stdin, stdout, stderr)
	}
	diagnostics := cliDiagnostics{args, stdout, stderr}
	syntaxError := diagnostics.syntaxError
	o, err := parse(args)
	if err != nil {
		return syntaxError(err.Error())
	}
	o.diagnostics = diagnostics
	if allowed, known := commandFlags[o.cmd]; known {
		for f := range o.set {
			global := f == "help" || f == "h" || f == "version"
			if !global && !allowed[f] {
				return syntaxError(fmt.Sprintf("flag --%s is not supported by %s", f, o.cmd))
			}
		}
	}
	if o.version || o.cmd == "version" {
		fmt.Fprint(stdout, versionText())
		return ExitOK
	}
	if o.help || o.cmd == "help" {
		fmt.Fprint(stdout, usage)
		return ExitOK
	}
	if o.cmd == "" {
		return diagnostics.usageError(func() { fmt.Fprint(stdout, usage) })
	}
	// Syntax first: bad commands and arguments are usage errors (exit 2) even
	// when the default policy path cannot be resolved.
	pid := 0
	switch o.cmd {
	case "timeline", "timeline-task":
		if len(o.positional) > 0 {
			return syntaxError("timeline commands take no arguments")
		}
		return runTimeline(o, stdout, stderr)
	case "scan", "doctor", "status", "disk-preview", "watch", "serve":
		if o.taskFile != "" && !o.timeline {
			return syntaxError("--task-file requires --timeline")
		}
		if len(o.positional) > 0 {
			return syntaxError(o.cmd + " takes no arguments")
		}
		if o.cmd == "serve" {
			// --listen and --allow-host come first (contracts/serve.md),
			// before anything that depends on the environment.
			if code := validateServe(o); code != ExitOK {
				return code
			}
		}
	case "plan":
		switch {
		case len(o.positional) == 0:
		case o.positional[0] == "list" && len(o.positional) == 1:
		case o.positional[0] == "show" && len(o.positional) == 2:
		default:
			return syntaxError("plan takes no arguments, or `list`, or `show <plan-id>`")
		}
		if len(o.positional) > 0 && (len(o.only) > 0 || len(o.runaway) > 0 || o.set["policy"] || o.escalate != "") {
			return syntaxError("--only, --runaway, --escalate and --policy apply only to plan creation")
		}
		if o.escalate != "" && (len(o.only) > 0 || len(o.runaway) > 0) {
			return syntaxError("--escalate cannot be combined with --only or --runaway")
		}
	case "audit":
		if len(o.positional) > 0 {
			return syntaxError("audit takes no arguments")
		}
	case "apply":
		if len(o.positional) != 1 {
			return syntaxError("apply needs exactly one <plan-id>")
		}
	case "explain":
		if len(o.positional) != 1 {
			return syntaxError("explain needs exactly one <pid>")
		}
		n, err := strconv.Atoi(o.positional[0])
		if err != nil || n <= 0 {
			return syntaxError("explain: <pid> must be a positive integer")
		}
		pid = n
	default:
		return syntaxError("unknown command " + strconv.Quote(o.cmd))
	}
	needsPolicy := o.cmd != "audit" && !(o.cmd == "plan" && len(o.positional) > 0)
	if !o.policySet && needsPolicy {
		p, err := paths.System().PolicyFile()
		switch {
		case err == nil:
			o.policy = p
		case o.cmd == "doctor":
			o.policyErr = err // doctor reports a degraded environment instead of failing
		default:
			fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
			return ExitRuntime
		}
	}
	switch o.cmd {
	case "plan":
		switch {
		case len(o.positional) == 0 && o.escalate != "":
			return runPlanEscalate(o, stdout, stderr)
		case len(o.positional) == 0:
			return runPlanCreate(o, stdout, stderr)
		case o.positional[0] == "list":
			return runPlanList(o, stdout, stderr)
		default:
			return runPlanShow(o, o.positional[1], stdout, stderr)
		}
	case "audit":
		return runAudit(o, stdout, stderr)
	case "apply":
		return runApply(o, o.positional[0], stdout, stderr)
	case "status", "disk-preview":
		return runStatus(o, stdout, stderr)
	case "watch":
		return runWatch(o, stdout, stderr)
	case "serve":
		return runServe(o, stdout, stderr)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	switch o.cmd {
	case "scan":
		return runScan(ctx, o, stdout, stderr)
	case "explain":
		return runExplain(ctx, o, pid, stdout, stderr)
	case "doctor":
		pr := doctor.System(runtime.GOOS, o.policy, o.policySet)
		pr.PolicyPathErr = o.policyErr
		pr.StateDir = o.stateDir
		if pol, err := policy.Load(o.policy, o.policySet); err == nil && o.policyErr == nil {
			// Probe monitoring exactly as status would: the effective budget
			// and monitored filesystems (spec 003 FR-042).
			home, _ := os.UserHomeDir()
			pr.HistoryWindow = monitor.HistoryWindow(pol)
			pr.Growth = monitor.GrowthTargets(pol)
			if oc := pol.Monitor.OpenClaw; oc != nil {
				pr.ProbeAddress, pr.ProbeTimeout = oc.URL, oc.Timeout
			}
			pr.MonitorSample = func(ctx context.Context) monitor.Sample {
				c := &monitor.HostCollector{Src: newSources(), Budget: pol.Monitor.SampleBudget, Filesystems: monitor.FSTargets(pol, home)}
				return c.Collect(ctx)
			}
		}
		caps := doctor.Run(ctx, pr)
		code := ExitOK
		for _, cp := range caps {
			if cp.Name == "policy-file" && cp.Status == doctor.Unavailable {
				code = ExitPolicy // full report is still printed; scripts see the policy error
			}
		}
		if o.json {
			if rc := writeJSON(stdout, stderr, map[string]any{"schema_version": report.SchemaVersion, "capabilities": caps}); rc != ExitOK {
				return rc
			}
			return code
		}
		if err := doctor.Write(stdout, caps); err != nil {
			fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
			return ExitRuntime
		}
		return code
	default:
		return syntaxError("unknown command " + strconv.Quote(o.cmd))
	}
}

// errOut prints an error with home-directory paths shortened (spec FR-023).
func errOut(stderr io.Writer, err error) {
	home, _ := os.UserHomeDir()
	fmt.Fprintf(stderr, "agent-reaper: %s\n", redact.New(home).String(err.Error()))
}

type cliDiagnostics struct {
	args           []string
	stdout, stderr io.Writer
}

func timelineArgument(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return arg == "timeline" || arg == "timeline-task"
	}
	name, _, _ := splitFlag(arg)
	return name == "timeline" || strings.HasPrefix(name, "task-file") || strings.HasPrefix(name, "incident")
}

// Malformed flags can obscure the command. Check the original arguments
// only on failure so a flag value never redirects a valid command.
func (u cliDiagnostics) usageError(diagnostic func()) int {
	for _, arg := range u.args {
		if arg == "disk-sweep" || (strings.HasPrefix(arg, "-") && strings.HasSuffix(arg, "=disk-sweep")) {
			return runSweep(nil, os.Stdin, u.stdout, u.stderr)
		}
	}
	for _, arg := range u.args {
		if timelineArgument(arg) {
			fmt.Fprintln(u.stderr, "agent-reaper: invalid timeline arguments. See --help.")
			return ExitUsage
		}
	}
	diagnostic()
	return ExitUsage
}

func (u cliDiagnostics) syntaxError(msg string) int {
	return u.usageError(func() {
		home, _ := os.UserHomeDir()
		fmt.Fprintf(u.stderr, "agent-reaper: %s\n\n%s", redact.New(home).String(msg), usage)
	})
}

// A blocked syscall may ignore cancellation. Let the command exit and
// leave room for the result if the call eventually returns.
func runBeforeDeadline(ctx context.Context, run func() bool) bool {
	if ctx.Err() != nil {
		return false
	}
	done := make(chan bool, 1)
	go func() { done <- ctx.Err() == nil && run() }()
	select {
	case ok := <-done:
		return ok && ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// Let writes to closed stdout return EPIPE so the command can exit 1.
func catchBrokenPipe() func() {
	brokenPipe := make(chan os.Signal, 1)
	signal.Notify(brokenPipe, syscall.SIGPIPE)
	return func() { signal.Stop(brokenPipe) }
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
}

func loadAndCollect(ctx context.Context, o *options, stderr io.Writer) (*classify.Result, int) {
	pol, err := policy.Load(o.policy, o.policySet)
	if err != nil {
		errOut(stderr, err)
		return nil, ExitPolicy
	}
	window := pol.SamplingWindow
	if o.sample != nil {
		if err := policy.CheckWindow(*o.sample, pol.IdleCPUPercent); err != nil {
			return nil, o.diagnostics.usageError(func() {
				fmt.Fprintf(stderr, "agent-reaper: --sample: %v\n", strings.TrimPrefix(err.Error(), "policy: "))
			})
		}
		window = *o.sample
	}
	home, _ := os.UserHomeDir()
	snap, err := newCollector().Collect(ctx, proc.Options{SampleWindow: window, Home: home})
	if err != nil {
		fmt.Fprintf(stderr, "agent-reaper: collect processes: %v\n", err)
		return nil, ExitRuntime
	}
	return classify.Classify(snap, pol), ExitOK
}

func runScan(ctx context.Context, o *options, stdout, stderr io.Writer) int {
	res, code := loadAndCollect(ctx, o, stderr)
	if code != ExitOK {
		return code
	}
	f := report.Filter{All: o.all, Verdicts: o.verdicts}
	var err error
	if o.json {
		err = report.WriteJSON(stdout, res, f)
	} else {
		err = report.WriteTable(stdout, res, f)
	}
	if err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
}

func runExplain(ctx context.Context, o *options, pid int, stdout, stderr io.Writer) int {
	res, code := loadAndCollect(ctx, o, stderr)
	if code != ExitOK {
		return code
	}
	if res.Snapshot.Changed[pid] {
		fmt.Fprintf(stderr, "agent-reaper: process %d changed identity during inspection\n", pid)
		return ExitNotFound
	}
	it := res.Items[pid]
	if it == nil {
		fmt.Fprintf(stderr, "agent-reaper: process %d not found (gone)\n", pid)
		return ExitNotFound
	}
	var err error
	if o.json {
		err = report.WriteExplainJSON(stdout, res, it)
	} else {
		err = report.WriteExplain(stdout, res, it)
	}
	if err != nil {
		fmt.Fprintf(stderr, "agent-reaper: %v\n", err)
		return ExitRuntime
	}
	return ExitOK
}
