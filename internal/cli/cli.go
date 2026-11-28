// Package cli implements the agent-reaper command line (contracts/cli.md).
// Every command in this package is read-only.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/doctor"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/redact"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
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

// Exit codes.
const (
	ExitOK       = 0
	ExitRuntime  = 1
	ExitUsage    = 2
	ExitNotFound = 3
	ExitPolicy   = 4
)

const usage = `agent-reaper — observe AI agent processes and explain what is safe to reclaim.

Usage:
  agent-reaper scan [--all] [--sample <dur>] [--verdict <v>[,<v>...]] [--json]
  agent-reaper explain <pid> [--sample <dur>] [--json]
  agent-reaper doctor [--json]
  agent-reaper version

Global flags:
  --policy <path>   policy file (default: $XDG_CONFIG_HOME/agent-reaper/policy.toml or ~/.config/agent-reaper/policy.toml)
  --json            machine-readable output
  --no-color        plain output (output is always plain in this version)

All commands are read-only: no process is signalled and no file is changed.
`

// Collector is replaceable in tests.
var newCollector = proc.NewCollector

type options struct {
	cmd        string
	positional []string
	policy     string
	policySet  bool
	json       bool
	all        bool
	sample     *time.Duration
	verdicts   []string
	help       bool
	version    bool
	set        map[string]bool // flags given on the command line
	policyErr  error           // default policy path could not be resolved (doctor only)
}

// commandFlags lists the flags each command accepts besides --help.
var commandFlags = map[string]map[string]bool{
	"scan":    {"policy": true, "json": true, "no-color": true, "all": true, "sample": true, "verdict": true},
	"explain": {"policy": true, "json": true, "no-color": true, "sample": true},
	"doctor":  {"policy": true, "json": true, "no-color": true},
	"version": {},
	"help":    {},
}

var valueFlags = map[string]bool{"policy": true, "sample": true, "verdict": true}
var boolFlags = map[string]bool{"json": true, "no-color": true, "all": true, "help": true, "h": true, "version": true}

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
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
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
			}
		case boolFlags[name]:
			if hasVal {
				return nil, fmt.Errorf("flag --%s does not take a value", name)
			}
			switch name {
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
	o, err := parse(args)
	if err != nil {
		return usageErr(stderr, err.Error())
	}
	if allowed, known := commandFlags[o.cmd]; known {
		for f := range o.set {
			global := f == "help" || f == "h" || f == "version"
			if !global && !allowed[f] {
				return usageErr(stderr, fmt.Sprintf("flag --%s is not supported by %s", f, o.cmd))
			}
		}
	}
	if o.version || o.cmd == "version" {
		commit, date := buildInfo()
		fmt.Fprintf(stdout, "agent-reaper %s commit %s built %s (%s/%s)\n", Version, commit, date, runtime.GOOS, runtime.GOARCH)
		return ExitOK
	}
	if o.help || o.cmd == "" || o.cmd == "help" {
		fmt.Fprint(stdout, usage)
		if o.cmd == "" && !o.help {
			return ExitUsage
		}
		return ExitOK
	}
	// Syntax first: bad commands and arguments are usage errors (exit 2) even
	// when the default policy path cannot be resolved.
	pid := 0
	switch o.cmd {
	case "scan", "doctor":
		if len(o.positional) > 0 {
			return usageErr(stderr, o.cmd+" takes no arguments")
		}
	case "explain":
		if len(o.positional) != 1 {
			return usageErr(stderr, "explain needs exactly one <pid>")
		}
		n, err := strconv.Atoi(o.positional[0])
		if err != nil || n <= 0 {
			return usageErr(stderr, "explain: <pid> must be a positive integer")
		}
		pid = n
	default:
		return usageErr(stderr, "unknown command "+strconv.Quote(o.cmd))
	}
	if !o.policySet {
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
		return usageErr(stderr, "unknown command "+strconv.Quote(o.cmd))
	}
}

// errOut prints an error with home-directory paths shortened (spec FR-023).
func errOut(stderr io.Writer, err error) {
	home, _ := os.UserHomeDir()
	fmt.Fprintf(stderr, "agent-reaper: %s\n", redact.New(home).String(err.Error()))
}

// usageErr prints a usage error; messages can echo user input, so they are
// redacted like every other output.
func usageErr(stderr io.Writer, msg string) int {
	home, _ := os.UserHomeDir()
	fmt.Fprintf(stderr, "agent-reaper: %s\n\n%s", redact.New(home).String(msg), usage)
	return ExitUsage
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
			fmt.Fprintf(stderr, "agent-reaper: --sample: %v\n", strings.TrimPrefix(err.Error(), "policy: "))
			return nil, ExitUsage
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
