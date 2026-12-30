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
	Tier        string       `json:"tier"`
	Transitions []Transition `json:"transitions,omitempty"`
	Suppressed  bool         `json:"suppressed"`
}

type Filesystem struct {
	Key        string   `json:"key"`
	Available  *float64 `json:"available_bytes"`
	Free       Metric   `json:"free"`
	TimeToFull Metric   `json:"time_to_full"`
	Rate       *Metric  `json:"fill_rate,omitempty"`
}

type Report struct {
	Stale       bool         `json:"history_stale"`
	Incomplete  bool         `json:"history_incomplete"`
	History     string       `json:"sample_history"`
	Tiers       string       `json:"f03_tiers"`
	Persistence string       `json:"persistence_evaluation"`
	Lineage     string       `json:"device_lineage"`
	Reason      string       `json:"reason"`
	Time        time.Time    `json:"time"`
	Cooldown    string       `json:"cooldown"`
	Filesystems []Filesystem `json:"filesystems"`
	Action      string       `json:"action"`
}

// Preview consumes F03 display state. A status transition is provisional and
// cannot advance an incident or count as a recorded recovery sample.
func Preview(p *policy.Policy, v monitor.View) Report {
	r := Report{
		Time: v.Sample.Time, Tiers: "provisional",
		Persistence: "unavailable", Lineage: "unavailable",
		Reason:   "Inherited tiers can reflect previous volumes. Only the integrated workflow in increment C can verify incident continuity and pressure persistence.",
		Cooldown: p.Monitor.Cooldown.String(), History: "current",
		Action: "operator only: inspect disk usage manually and recheck status. " +
			"Candidate inventory, worktree checks, owner evidence and delivery unavailable. No request sent.",
	}
	h := v.History
	r.Stale = v.Stale
	r.Incomplete = h.Skipped != 0 || h.Damaged != 0 || h.InProgress || v.Derived.Skipped != 0
	switch {
	case !h.Available || h.Latest == nil:
		r.History = "unavailable"
	case v.Stale:
		r.History = "stale"
	case r.Incomplete:
		r.History = "incomplete"
	}
	metric := func(key string) Metric {
		s, ok := v.State.Subjects[key]
		if !ok {
			return Metric{Tier: "unknown"}
		}
		m := Metric{Tier: alert.Display(s), Suppressed: s.EntrySuppressed}
		for _, e := range v.Transitions {
			if e.Subject == key {
				m.Transitions = append(m.Transitions, Transition{Kind: e.Kind, From: e.From, To: e.To, Suppressed: e.Suppressed})
			}
		}
		return m
	}
	for _, f := range v.Sample.Filesystems {
		x := Filesystem{Key: f.Key, Free: metric(monitor.FSFreeSubject(f.Key)), TimeToFull: metric(monitor.FSTTFSubject(f.Key))}
		if f.Available.OK() {
			x.Available = &f.Available.Num
		}
		if f.FillRateWarning != nil {
			m := metric(monitor.FSRateSubject(f.Key))
			x.Rate = &m
		}
		r.Filesystems = append(r.Filesystems, x)
	}
	return r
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
	if showEntrySuppression {
		s += " [suppressed]"
	}
	return s
}

func (r Report) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Disk preview %s  sample history %s  cooldown %s\n", r.Time.Format(time.RFC3339), r.History, r.Cooldown)
	fmt.Fprintf(&b, "History stale %t  incomplete %t\n", r.Stale, r.Incomplete)
	fmt.Fprintf(&b, "%s F03 tiers and transitions  persistence evaluation %s  device lineage %s\n%s\n", strings.ToUpper(r.Tiers), r.Persistence, r.Lineage, r.Reason)
	for _, f := range r.Filesystems {
		available := "unknown"
		if f.Available != nil {
			available = fmt.Sprintf("%.0f bytes", *f.Available)
		}
		fmt.Fprintf(&b, "%q  available %s  free %s  time-to-full %s", f.Key, available, f.Free, f.TimeToFull)
		if f.Rate != nil {
			fmt.Fprintf(&b, "  fill rate %s", f.Rate)
		}
		b.WriteByte('\n')
	}
	return b.String() + r.Action
}
