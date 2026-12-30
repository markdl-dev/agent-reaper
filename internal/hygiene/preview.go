// Package hygiene projects monitor observations into operator-only disk reports.
package hygiene

import (
	"fmt"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

type Transition struct {
	Kind       string `json:"kind"`
	From       string `json:"from"`
	To         string `json:"to"`
	Suppressed bool   `json:"suppressed"`
}

type Metric struct {
	Sustained   bool         `json:"sustained"`
	Tier        string       `json:"tier"`
	Transitions []Transition `json:"transitions,omitempty"`
	Suppressed  bool         `json:"suppressed"`
}

type Filesystem struct {
	History       string   `json:"history"`
	HistoryReason string   `json:"history_reason,omitempty"`
	Key           string   `json:"key"`
	Available     *float64 `json:"available_bytes"`
	Free          Metric   `json:"free"`
	TimeToFull    Metric   `json:"time_to_full"`
	Rate          *Metric  `json:"fill_rate,omitempty"`
}

type Report struct {
	Time        time.Time    `json:"time"`
	History     string       `json:"history"`
	Persistence string       `json:"persistence"`
	Cooldown    string       `json:"cooldown"`
	Filesystems []Filesystem `json:"filesystems"`
	Action      string       `json:"action"`
}

// Preview consumes F03 display state. A status transition is provisional and
// cannot advance an incident or count as a recorded recovery sample.
func Preview(p *policy.Policy, v monitor.View) Report {
	r := Report{
		Time: v.Sample.Time, Persistence: p.Monitor.Persistence.String(),
		Cooldown: p.Monitor.Cooldown.String(), History: "current",
		Action: "operator only: inspect disk usage manually and recheck status. " +
			"Candidate inventory, worktree checks, owner evidence and delivery unavailable. No request sent.",
	}
	h := v.History
	switch {
	case !h.Available || h.Latest == nil:
		r.History = "unavailable"
	case h.Skipped != 0 || h.Damaged != 0 || h.InProgress:
		r.History = "incomplete"
	case v.Stale:
		r.History = "stale"
	}
	metric := func(f monitor.Filesystem, key string, current bool) Metric {
		s, ok := v.State.Subjects[key]
		if !ok {
			return Metric{Tier: "unknown"}
		}
		m := Metric{Tier: alert.Display(s), Suppressed: s.EntrySuppressed}
		if current && s.Readable && s.Tier > alert.OK && s.Recovery == 0 {
			start := v.Sample.Time.Add(-p.Monitor.Persistence)
			m.Sustained = !s.Since.IsZero() && !s.Since.After(start) && continuous(v, f, key, start, p.Monitor.MaxGap)
		}
		for _, e := range v.Transitions {
			if e.Subject == key {
				m.Transitions = append(m.Transitions, Transition{Kind: e.Kind, From: e.From, To: e.To, Suppressed: e.Suppressed})
			}
		}
		return m
	}
	for _, f := range v.Sample.Filesystems {
		reason := historyUncertainty(f, v, r.History)
		x := Filesystem{Key: f.Key, History: "current", HistoryReason: reason}
		if reason != "" {
			x.History = "uncertain"
		}
		x.Free = metric(f, monitor.FSFreeSubject(f.Key), reason == "")
		x.TimeToFull = metric(f, monitor.FSTTFSubject(f.Key), reason == "")
		if f.Available.OK() {
			x.Available = &f.Available.Num
		}
		if f.FillRateWarning != nil {
			m := metric(f, monitor.FSRateSubject(f.Key), reason == "")
			x.Rate = &m
		}
		r.Filesystems = append(r.Filesystems, x)
	}
	return r
}

// F03 tracks subjects by display key. Its provisional tier can survive a
// remount, so qualify the history separately even during recovery.
func historyUncertainty(f monitor.Filesystem, v monitor.View, history string) string {
	h := v.History
	if history != "current" || h.Latest == nil {
		return "sample history " + history
	}
	if reason := compareDevice(f, h.Latest.Sample); reason != "" {
		return reason
	}

	// Each F03 subject has its own entry time. Check the entire carried
	// interval, even if it predates the shorter persistence window.
	for _, key := range []string{monitor.FSFreeSubject(f.Key), monitor.FSTTFSubject(f.Key), monitor.FSRateSubject(f.Key)} {
		tier := v.State.Subjects[key]
		if tier.Tier == alert.OK || tier.Since.Equal(v.Sample.Time) {
			continue
		}
		if tier.Since.IsZero() || tier.Since.After(v.Sample.Time) {
			return "invalid tier entry time"
		}
		found := false
		for i := len(h.Samples) - 1; i >= 0; i-- {
			sample := h.Samples[i]
			if sample.Time.Before(tier.Since) {
				break
			}
			if sample.Boot == "" || sample.Boot != v.Sample.Boot {
				return "tier boot identity uncertain"
			}
			if reason := compareDevice(f, sample); reason != "" {
				return reason
			}
			if sample.Time.Equal(tier.Since) {
				if found {
					return "ambiguous tier entry sample"
				}
				found = true
			}
		}
		if !found {
			return "tier entry sample missing"
		}
	}
	return ""
}

func compareDevice(f monitor.Filesystem, sample monitor.Sample) string {
	var previous *monitor.Filesystem
	for i := range sample.Filesystems {
		prior := &sample.Filesystems[i]
		if prior.Key != f.Key {
			continue
		}
		if previous != nil {
			return "ambiguous filesystem"
		}
		previous = prior
	}
	switch {
	case previous == nil:
		return "missing filesystem"
	case f.Device == 0 || previous.Device == 0:
		return "device unavailable"
	case previous.Device != f.Device:
		return "device changed"
	case !previous.Available.OK() || !previous.FreeShare.OK() || !f.Available.OK() || !f.FreeShare.OK():
		return "reading unavailable"
	}
	return ""
}

func (m Metric) String() string {
	s := m.Tier
	showEntrySuppression := m.Suppressed
	for _, event := range m.Transitions {
		s += " (" + event.Kind + " " + event.From + " -> " + event.To
		if event.Suppressed {
			s += " [suppressed]"
			if event.Kind == alert.KindTier && event.To == m.Tier {
				showEntrySuppression = false
			}
		}
		s += ")"
	}
	if m.Sustained {
		s += " [sustained]"
	}
	if showEntrySuppression {
		s += " [suppressed]"
	}
	return s
}

func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Disk preview %s  sample history %s  persistence %s  cooldown %s\n", r.Time.Format(time.RFC3339), r.History, r.Persistence, r.Cooldown)
	for _, f := range r.Filesystems {
		available := "unknown"
		if f.Available != nil {
			available = fmt.Sprintf("%.0f bytes", *f.Available)
		}
		fmt.Fprintf(&b, "%q  history %s", f.Key, f.History)
		if f.HistoryReason != "" {
			fmt.Fprintf(&b, " (%s)", f.HistoryReason)
		}
		fmt.Fprintf(&b, "  available %s  free %s  time-to-full %s", available, f.Free, f.TimeToFull)
		if f.Rate != nil {
			fmt.Fprintf(&b, "  fill rate %s", f.Rate)
		}
		b.WriteByte('\n')
	}
	return b.String() + r.Action
}

// continuous checks sampling coverage only. Severity and its start time
// come from F03. Do not bridge a missing reading or a changed mount.
func continuous(v monitor.View, f monitor.Filesystem, key string, start time.Time, maxGap time.Duration) bool {
	if f.Device == 0 || !f.Available.OK() || v.Sample.Boot == "" {
		return false
	}
	for _, event := range v.History.Events {
		if event.Subject != key || event.Kind != alert.KindAvailability || event.Time.Before(start) {
			continue
		}
		// A restoration exactly at start opens a complete readable interval.
		if !event.Time.Equal(start) || event.From != "unreadable" || event.To != "readable" {
			return false
		}
	}
	next := v.Sample.Time
	for i := len(v.History.Samples) - 1; i >= 0; i-- {
		sample := v.History.Samples[i]
		if sample.Boot != v.Sample.Boot || !sample.Time.Before(next) || next.Sub(sample.Time) > maxGap {
			return false
		}
		found := false
		for _, prior := range sample.Filesystems {
			if prior.Key == f.Key {
				if found || prior.Device != f.Device || !prior.Available.OK() || !prior.FreeShare.OK() {
					return false
				}
				found = true
			}
		}
		if !found {
			return false
		}
		if !sample.Time.After(start) {
			return true
		}
		next = sample.Time
	}
	return false
}
