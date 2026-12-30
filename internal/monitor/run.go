package monitor

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// FSTargets returns the monitored filesystems: the home directory's ("~")
// first, then the configured extras keyed by their redacted path (FR-007).
func FSTargets(p *policy.Policy, home string) []FSTarget {
	if trimmed := strings.TrimRight(home, "/"); trimmed != "" {
		home = trimmed
	} else if home != "" {
		home = "/" // a home directory of "/" stays the root filesystem
	}
	out := []FSTarget{{Key: "~", Path: home}}
	r := redact.New(home)
	seen := map[string]int{home: 0} // cleaned raw path -> target index
	keys := map[string]bool{"~": true}
	for _, f := range p.Monitor.Filesystems {
		if i, dup := seen[f.Path]; dup {
			// The same filesystem path configured again (for example the home
			// directory): merge its absolute thresholds into the one target so a
			// subject is observed once per sample.
			t := &out[i]
			if f.FreeBytesWarning != nil {
				t.FreeBytesWarning = f.FreeBytesWarning
			}
			if f.FreeBytesCritical != nil {
				t.FreeBytesCritical = f.FreeBytesCritical
			}
			if f.FillRateWarning != nil {
				t.FillRateWarning = f.FillRateWarning
			}
			continue
		}
		// Display keys are redacted; distinct paths that redact alike get a
		// numeric suffix so each keeps its own subject.
		key := r.String(f.Path)
		for n := 2; keys[key]; n++ {
			key = fmt.Sprintf("%s#%d", r.String(f.Path), n)
		}
		keys[key] = true
		seen[f.Path] = len(out)
		out = append(out, FSTarget{Key: key, Path: f.Path, FreeBytesWarning: f.FreeBytesWarning,
			FreeBytesCritical: f.FreeBytesCritical, FillRateWarning: f.FillRateWarning})
	}
	return out
}

// Params returns the alert evaluation settings from policy.
func Params(p *policy.Policy) alert.Params {
	m := p.Monitor
	return alert.Params{ClearSamples: m.ClearSamples, Cooldown: m.Cooldown, MaxGap: m.MaxGap}
}

// HistoryWindow is how far back status and watch read recorded history.
func HistoryWindow(p *policy.Policy) time.Duration {
	m := p.Monitor
	w := m.RateWindow
	for _, d := range []time.Duration{m.Persistence, m.MaxGap} {
		if d > w {
			w = d
		}
	}
	return w + 5*time.Minute
}

// View is everything status and watch render for one sample.
type View struct {
	Sample       Sample
	Derived      Derived
	Observations []alert.Observation
	State        alert.State   // evaluated state (recorded by watch, display-only for status)
	Transitions  []alert.Event // transitions this sample produced
	Overall      string
	History      HistoryView
	Stale        bool
	Recorded     bool
	RecordReason string
	Settings     []string
	CapUnmet     bool
	// Growth is each configured growth target from recorded history
	// (increment C); status never measures.
	Growth []GrowthTargetView
	// GrowthRecorded is how many growth records watch appended with this
	// sample.
	GrowthRecorded int
}

// Evaluate derives, observes and evaluates a sample against recorded
// history without writing anything (status, FR-023, FR-037).
func Evaluate(p *policy.Policy, s Sample, hv HistoryView, interval time.Duration) View {
	d := Derive(s, hv.Samples, p.Monitor.RateWindow)
	d.Skipped += hv.Skipped
	if s.Agents != nil {
		d.PersistentHighCPU = PersistentHighCPU(s, hv.Samples, p.Cleanup.RunawayCPUPercent, p.Monitor.Persistence, p.Monitor.MaxGap)
		s.Agents = applyPersistence(s.Agents, d.PersistentHighCPU)
	}
	obs := Observe(s, d, p.Monitor.Thresholds, p.Monitor.RecoveryMargin)
	prev := hv.LatestState()
	stale := alert.IsStale(Params(p), prev, alert.Clock{Now: s.Time, Boot: s.Boot, Interval: interval})
	held := prev.Subjects
	if stale {
		held = nil // stale state is ignored (FR-023): nothing carried or prioritized from it
	}
	growth := BuildGrowthView(GrowthTargets(p), hv.Growth, p.Monitor.Growers)
	obs = append(obs, GrowthObservations(growth, p.Monitor.RecoveryMargin, held)...)
	if s.Probe != nil {
		obs = append(obs, probeObservation(s.Probe))
	}
	if !stale {
		// Stale state is ignored by alert.Evaluate; nothing is carried from it.
		obs = holdAgentWarnings(prev, s, obs)
		obs = append(obs, carryAgentSubjects(prev, s, obs)...)
	}
	st, ev := alert.Evaluate(Params(p), prev, obs, alert.Clock{Now: s.Time, Boot: s.Boot, Interval: interval})
	return View{Sample: s, Derived: d, Observations: obs, State: st, Transitions: ev, Overall: alert.Overall(st),
		History: hv, Stale: stale, Settings: p.Monitor.NonDefault(), Growth: growth}
}

// Status runs one read-only status sample (FR-037). stateDir may be empty
// when no state directory exists.
func Status(ctx context.Context, p *policy.Policy, c *HostCollector, stateDir string) View {
	return status(ctx, p, c, stateDir, HistoryWindow(p))
}

// DiskPreview includes the preceding sample that can bracket the
// persistence boundary, even when it lies outside the usual rate window.
func DiskPreview(ctx context.Context, p *policy.Policy, c *HostCollector, stateDir string) View {
	window := max(HistoryWindow(p), p.Monitor.Persistence+p.Monitor.MaxGap)
	return status(ctx, p, c, stateDir, window)
}

func status(ctx context.Context, p *policy.Policy, c *HostCollector, stateDir string, window time.Duration) View {
	s := c.Collect(ctx)
	hv := HistoryView{Reason: "no state directory yet (history comes from `agent-reaper watch`)"}
	if stateDir != "" {
		// The future cutoff is the read time: a concurrent watch may record
		// after this sample's collection started (derivation still ignores
		// samples not older than s).
		hv = OpenHistory(stateDir, s.Time.Add(-window), time.Now().UTC())
	}
	return Evaluate(p, s, hv, 0)
}

// RecentEvents returns up to n most recent recorded events, newest last.
func RecentEvents(hv HistoryView, n int) []alert.Event {
	ev := append([]alert.Event(nil), hv.Events...)
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].Time.Before(ev[j].Time) })
	if len(ev) > n {
		ev = ev[len(ev)-n:]
	}
	return ev
}
