package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/timeline"
)

// newSources and newOpenFiles are replaceable in tests.
var (
	newSources   = monitor.DefaultSources
	newOpenFiles = proc.OpenFiles
)

func monitorSetup(o *options, stderr io.Writer) (*policy.Policy, *monitor.HostCollector, string, int) {
	pol, err := policy.Load(o.policy, o.policySet)
	if err != nil {
		errOut(stderr, err)
		return nil, nil, "", ExitPolicy
	}
	home, _ := os.UserHomeDir()
	c := &monitor.HostCollector{Src: newSources(), Budget: pol.Monitor.SampleBudget, Filesystems: monitor.FSTargets(pol, home),
		Agents: &monitor.AgentCollector{Procs: newCollector(), Policy: pol, Home: home, OpenFiles: newOpenFiles, Identity: proc.ReadIdentity}}
	if oc := pol.Monitor.OpenClaw; oc != nil {
		// Opt-in only: without [monitor.openclaw] nothing touches the network
		// (FR-033).
		c.Probe = &monitor.ProbeConfig{URL: oc.URL, Timeout: oc.Timeout}
	}
	return pol, c, home, ExitOK
}

// runStatus takes one read-only sample (spec 003 FR-037). It never creates
// the state directory, never takes the lock and writes nothing (FR-001).
func runStatus(o *options, stdout, stderr io.Writer) int {
	pol, c, home, code := monitorSetup(o, stderr)
	if code != ExitOK {
		return code
	}
	sd, err := openStateDir(o, false)
	stateDir := ""
	switch {
	case err != nil:
		// An unusable state directory only makes history unavailable.
		stateDir = ""
	case sd != nil:
		stateDir = sd.Path
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if o.cmd == "disk-preview" {
		c.Agents = nil
		c.Probe = nil
		report := hygiene.Preview(pol, monitor.Status(ctx, pol, c, stateDir))
		if o.json {
			return writeJSON(stdout, stderr, report)
		}
		if _, err := fmt.Fprintln(stdout, report); err != nil {
			errOut(stderr, err)
			return ExitRuntime
		}
		return ExitOK
	}
	v := monitor.Status(ctx, pol, c, stateDir)
	if err != nil {
		v.History.Reason = "state directory unusable: " + err.Error()
	}
	if o.json {
		if err := report.WriteStatusJSON(stdout, v, home); err != nil {
			errOut(stderr, err)
			return ExitRuntime
		}
		return ExitOK
	}
	if err := report.WriteStatusText(stdout, v, home); err != nil {
		errOut(stderr, err)
		return ExitRuntime
	}
	return ExitOK
}

// runWatch samples in the foreground, recording each sample (FR-038). It
// stops after --count samples or on interrupt and exits 0 either way.
func runWatch(o *options, stdout, stderr io.Writer) int {
	pol, c, home, code := monitorSetup(o, stderr)
	if code != ExitOK {
		return code
	}
	interval := pol.Monitor.Interval
	if o.interval != nil {
		interval = *o.interval
	}
	sd, err := openStateDir(o, true)
	if err != nil {
		return cleanupExit(stderr, err)
	}
	rec := &monitor.Recorder{Dir: sd, Params: monitor.Params(pol), Interval: interval, Retention: pol.Monitor.Retention,
		Cap: pol.Monitor.HistoryCap, Window: monitor.HistoryWindow(pol)}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// Growth targets are measured only here, one at a time in their own
	// goroutine, never delaying the sampling cadence (FR-032).
	var growth *monitor.GrowthRunner
	if targets := monitor.GrowthTargets(pol); len(targets) > 0 {
		growth = &monitor.GrowthRunner{Targets: targets, Interval: pol.Monitor.GrowthInterval, Timeout: pol.Monitor.GrowthTimeout}
		now := time.Now().UTC()
		hv := monitor.OpenHistory(sd.Path, now.Add(-monitor.HistoryWindow(pol)), now)
		growth.Start(ctx, monitor.LastMeasured(hv.Growth))
	}
	var sampler lossSampler
	if o.timeline {
		sampler.configure(sd, o.taskFile, c.Src.BootID)
	}
	start := time.Now()
	for n := 0; o.count == 0 || n < o.count; n++ {
		if n > 0 {
			// Next interval boundary after the previous sample finished
			// (never early).
			elapsed := time.Since(start)
			next := start.Add((elapsed/interval + 1) * interval)
			if sampler.detail {
				sampler.between(ctx, pol.Monitor.Loss, next)
			}
			t := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				t.Stop()
				return ExitOK
			case <-t.C:
			}
		}
		if ctx.Err() != nil {
			return ExitOK
		}
		v := watchOnce(ctx, pol, c, rec, sd, interval, growth, &sampler)
		interrupted := ctx.Err() != nil
		if interrupted && !v.Recorded && len(v.LossAlerts) == 0 {
			return ExitOK // interrupted mid-sample: nothing was written, nothing to show
		}
		var werr error
		if o.json {
			werr = report.WriteWatchJSON(stdout, v, home)
		} else {
			werr = report.WriteWatchLine(stdout, v, home)
		}
		if werr != nil {
			errOut(stderr, werr)
			return ExitRuntime
		}
		if interrupted {
			return ExitOK // a sample recorded as the interrupt arrived is still shown
		}
	}
	return ExitOK
}

func watchOnce(ctx context.Context, pol *policy.Policy, c *monitor.HostCollector, rec *monitor.Recorder, sd *state.Dir, interval time.Duration, growth *monitor.GrowthRunner, sampler *lossSampler) monitor.View {
	s := c.CollectWithLoss(ctx, func(remaining time.Duration) []monitor.LossScope {
		return sampler.collect(ctx, pol.Monitor.Loss, remaining)
	})
	hv := monitor.OpenHistory(sd.Path, s.Time.Add(-monitor.HistoryWindow(pol)), time.Now().UTC()) // read-time cutoff
	v := monitor.Evaluate(pol, s, hv, interval)
	if ctx.Err() != nil {
		return v
	}
	var measured []monitor.GrowthRecord
	if growth != nil {
		measured = growth.Take() // completed measurements only; never waits
	}
	res := rec.RecordWithGrowth(s, measured, func(s monitor.Sample, hv monitor.HistoryView) monitor.View {
		return monitor.Evaluate(pol, s, hv, interval)
	})
	if growth != nil && res.GrowthRecorded < len(measured) {
		growth.Requeue(measured[res.GrowthRecorded:]) // recorded with a later sample
	}
	v = watchResult(v, res)
	// File-only retries do not emit watch output. Drain each recovered
	// slot once, in policy order, at the next host sample.
	v.LossRecovered = sampler.lossRecovery.take()
	if sampler.detail {
		sampler.pass.Recovered = sampler.timelineRecovery.take()
		v.Timeline = sampler.record(ctx, v, false)
		v.Timeline.Recovered = sampler.pass.Recovered
	}
	return v
}

func watchResult(v monitor.View, res monitor.RecordResult) monitor.View {
	if res.Recorded && res.View != nil {
		v = *res.View // evaluated from the history re-read under the lock
	} else {
		v.LossAlerts = res.VisibleLoss
	}
	v.Recorded, v.RecordReason, v.CapUnmet, v.GrowthRecorded = res.Recorded, res.Reason, res.Prune.CapUnmet, res.GrowthRecorded
	return v
}

// Keep the actual worker slot occupied until the last syscall returns.
// A late result releases the slot but never becomes a fresh measurement.
type walkResult struct {
	scope       monitor.LossScope
	subset      monitor.LossScope
	protected   bool
	unsafeState bool
	files       map[hygiene.FileID]hygiene.FileObservation
}

// A protected worktree can resume timeline measurements while its
// ordinary rapid loss measurement remains incomplete.
type scopeRecovery struct {
	missed, recovered [policy.MaxLossTargets]bool
}

func (r *scopeRecovery) observe(slot int, available bool) bool {
	resumed := available && r.missed[slot]
	r.missed[slot] = !available
	if resumed {
		r.recovered[slot] = true
	}
	return resumed
}

func (r *scopeRecovery) take() []int {
	var slots []int
	for i, ok := range r.recovered {
		if ok {
			slots = append(slots, i+1)
			r.recovered[i] = false
		}
	}
	return slots
}

type lossSampler struct {
	session          *timelineSession
	walk             func(context.Context, string, int, []hygiene.FileID, *hygiene.Sightings) (hygiene.Inventory, map[hygiene.FileID]hygiene.FileObservation)
	pending          [policy.MaxLossTargets]chan walkResult
	lossRecovery     scopeRecovery
	timelineRecovery scopeRecovery
	unsafeState      bool
	detail           bool
	pass             timeline.Pass
}

// Check state inside the bounded slot worker. A replacement during
// the walk makes both the history total and the file list unusable.
func (l *lossSampler) walkTarget(ctx context.Context, t policy.LossTarget, limit int, detail *hygiene.Sightings) walkResult {
	var exclude []hygiene.FileID
	unsafe := walkResult{scope: monitor.LossScope{Kind: t.Kind, Gap: "incomplete"}, unsafeState: true}
	if detail != nil {
		exclude = l.session.recorderIDs(ctx)
		if len(exclude) == 0 {
			return unsafe
		}
	}
	inv, files := l.walk(ctx, t.Path, limit, exclude, detail)
	r := walkResult{scope: inv.LossScope(t), files: files}
	if detail != nil && ctx.Err() == nil {
		if !slices.Equal(l.session.recorderIDs(ctx), exclude) {
			return unsafe
		}
		r.subset, r.protected = inv.TimelineScope(t)
	}
	return r
}

func (l *lossSampler) collect(parent context.Context, targets []policy.LossTarget, remaining time.Duration) []monitor.LossScope {
	l.pass = timeline.Pass{}
	l.unsafeState = false
	if len(targets) == 0 {
		return nil
	}
	if l.walk == nil {
		l.walk = hygiene.WatchInventory
	}
	ctx, cancel := context.WithTimeout(parent, min(remaining, 250*time.Millisecond))
	defer cancel()
	out := make([]monitor.LossScope, len(targets))
	l.pass.Scopes = make([]monitor.LossScope, len(out))
	l.pass.Protected = make([]bool, len(out))
	l.pass.Files = make([]map[hygiene.FileID]hygiene.FileObservation, len(targets))
	started := make([]bool, len(targets))
	sightings := make([]*hygiene.Sightings, len(targets))
	deadline, _ := ctx.Deadline()
	for i, t := range targets {
		out[i] = monitor.LossScope{Kind: t.Kind, Gap: "timeout"}
		if l.pending[i] != nil {
			select {
			case <-l.pending[i]:
				l.pending[i] = nil
			default:
				continue
			}
		}
		if remaining <= 0 {
			out[i].Gap = "budget_exhausted"
			continue
		}
		if ctx.Err() != nil {
			continue
		}
		done := make(chan walkResult, 1)
		l.pending[i] = done
		started[i] = true
		if l.detail {
			sightings[i] = &hygiene.Sightings{}
		}
		go func() {
			r := l.walkTarget(ctx, t, 2048/len(targets), sightings[i])
			if ctx.Err() != nil || !time.Now().Before(deadline) {
				r = walkResult{scope: monitor.LossScope{Kind: t.Kind, Gap: "timeout"}}
			}
			done <- r
		}()
	}
	for i, ok := range started {
		if ok {
			var r walkResult
			select {
			case r = <-l.pending[i]:
			case <-ctx.Done():
				// An earlier slow slot may have consumed the whole wait.
				select {
				case r = <-l.pending[i]:
				default:
					continue
				}
			}
			l.pending[i] = nil
			l.unsafeState = l.unsafeState || r.unsafeState
			out[i] = r.scope
			l.pass.Files[i] = r.files
			if r.subset.Bytes != nil {
				l.pass.Scopes[i] = r.subset
				l.pass.Protected[i] = r.protected
			}
		}
	}
	l.pass.Finished = time.Now().UTC()
	for i, x := range out {
		if x.Gap == "timeout" && sightings[i] != nil {
			l.pass.Files[i] = sightings[i].Presence()
		}
		if l.pass.Scopes[i].Bytes == nil {
			l.pass.Scopes[i] = x
		}
		resumed := l.lossRecovery.observe(i, x.Bytes != nil)
		if l.detail {
			resumed = l.timelineRecovery.observe(i, l.pass.Scopes[i].Bytes != nil)
		}
		if resumed {
			l.pass.Recovered = append(l.pass.Recovered, i+1)
		}
	}
	return out
}
