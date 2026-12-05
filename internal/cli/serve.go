package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/dashboard"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// runServe starts the read-only dashboard in the foreground (spec 004;
// contracts/serve.md). Order: validate --listen and --allow-host (exit 2 or
// 5, before anything else), load the policy (4), validate the state
// directory (5), then bind and write this start's token file under the state
// lock (1 port in use, 6 lock busy, 5 unsafe token entries). It runs until
// SIGINT or SIGTERM and exits 0. There is no option that enables actions or
// disables a check (FR-005, FR-020).
// serveArgs holds the validated --listen and --allow-host values.
type serveArgs struct {
	listen dashboard.ListenAddress
	allow  []string
}

// validateServe checks --listen and --allow-host before the default policy
// path or the state directory is resolved, so their exit codes (2, 5) never
// depend on the environment.
func validateServe(o *options, stderr io.Writer) int {
	listen := dashboard.DefaultListen
	if o.set["listen"] {
		listen = o.listen
	}
	la, err := dashboard.ParseListen(listen, dashboard.SystemInterfaceAddrs)
	if err != nil {
		return serveExit(stderr, err)
	}
	sa := &serveArgs{listen: la}
	for _, h := range o.allowHosts {
		name, err := dashboard.ValidateAllowHost(h)
		if err != nil {
			return serveExit(stderr, err)
		}
		sa.allow = append(sa.allow, name)
	}
	o.serve = sa
	return ExitOK
}

func runServe(o *options, stdout, stderr io.Writer) int {
	if o.serve == nil {
		if code := validateServe(o, stderr); code != ExitOK {
			return code
		}
	}
	la, allow := o.serve.listen, o.serve.allow
	// The same policy, collectors and optional loopback probe as status.
	pol, mc, home, code := monitorSetup(o, stderr)
	if code != ExitOK {
		return code
	}
	sd, err := openStateDir(o, true)
	if err != nil {
		return serveExit(stderr, err)
	}
	collect := func(ctx context.Context) (*classify.Result, error) {
		snap, err := newCollector().Collect(ctx, proc.Options{SampleWindow: pol.SamplingWindow, Home: home})
		if err != nil {
			return nil, err
		}
		return classify.Classify(snap, pol), nil
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// Status and audit read the state directory without the lock (FR-021,
	// FR-046): monitor.Status reads history read-only; the ledger read is
	// lock-free and the dashboard's view never probes the lock.
	status := func(ctx context.Context) monitor.View { return monitor.Status(ctx, pol, mc, sd.Path) }
	readAudit := func() (*audit.Log, error) { return audit.New(sd).Read() }
	run, err := dashboard.Start(ctx, dashboard.Config{Listen: la, AllowHosts: allow, State: sd, Collect: collect,
		Status: status, ReadAudit: readAudit, Home: home, LockRetry: dashboard.LockRetry})
	if errors.Is(err, context.Canceled) {
		return ExitOK // interrupted while starting: nothing written, nothing served
	}
	if err != nil {
		return serveExit(stderr, err)
	}
	// The token file path is redacted and sanitized like every other output
	// (Principle VI): ordinary paths stay intact, secret-shaped segments and
	// control characters do not reach the terminal. If these lines cannot be
	// written, the operator cannot find the dashboard: stop instead of
	// serving unseen.
	msg := fmt.Sprintf("agent-reaper dashboard listening on %s\nlogin token file: %s\n"+
		"the token works for one login until %s; restart serve for a new one\n"+
		"read-only: no signals and no plans; the token file above is the only file it writes; press Ctrl-C to stop\n",
		run.URL, displayPath(run.TokenPath), run.ExpiresAt.UTC().Format(time.RFC3339))
	if _, err := io.WriteString(stdout, msg); err != nil {
		run.Close()
		errOut(stderr, fmt.Errorf("cannot print the dashboard address: %w", err))
		return ExitRuntime
	}
	if err := run.Serve(ctx); err != nil {
		errOut(stderr, err)
		return ExitRuntime
	}
	return ExitOK
}

// serveExit maps start errors to exit codes (contracts/serve.md).
func serveExit(stderr io.Writer, err error) int {
	var ue *dashboard.UsageError
	if errors.As(err, &ue) {
		return usageErr(stderr, err.Error())
	}
	errOut(stderr, err)
	var re *dashboard.RefusedError
	var se *state.Error
	var le *dashboard.ListenError
	switch {
	case errors.Is(err, state.ErrBusy):
		return ExitBusy
	case errors.As(err, &le):
		return ExitRuntime
	case errors.As(err, &re), errors.As(err, &se):
		return ExitRefused
	}
	return ExitRuntime
}
