package alert

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// Tier is an alert tier. Unknown is not a tier: an unreadable subject keeps
// its last tier and is displayed as unknown (spec FR-021).
type Tier int

// Tiers, in increasing severity.
const (
	OK Tier = iota
	Warning
	Critical
)

func (t Tier) String() string {
	switch t {
	case Warning:
		return "warning"
	case Critical:
		return "critical"
	default:
		return "ok"
	}
}

// MarshalText encodes a tier by name.
func (t Tier) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// UnmarshalText decodes a tier name; an unknown name is an error, so a
// damaged record is skipped instead of silently clearing a tier.
func (t *Tier) UnmarshalText(b []byte) error {
	switch string(b) {
	case "ok":
		*t = OK
	case "warning":
		*t = Warning
	case "critical":
		*t = Critical
	default:
		return fmt.Errorf("unknown alert tier %q", b)
	}
	return nil
}

// Params are the evaluation settings from policy (spec FR-020…FR-023).
type Params struct {
	ClearSamples int           // consecutive recovery samples needed
	Cooldown     time.Duration // suppression window
	MaxGap       time.Duration // staleness bound together with 2 x interval
}

// Clock describes the sample being evaluated.
type Clock struct {
	Now      time.Time
	Boot     string
	Interval time.Duration // the watch interval (0 for status)
}

// Observation is one subject's reading for this sample.
type Observation struct {
	Subject  string
	Readable bool
	Reason   string
	Cond     Conditions
	Value    any
	// WarnThreshold and CritThreshold are reported in events for the tier
	// entered or left.
	WarnThreshold any
	CritThreshold any
	// Host marks an applicable host metric: when unreadable it makes the
	// overall state unknown (FR-017).
	Host bool
}

// SubjectState is the persisted alert state of one subject (data-model.md
// AlertState).
type SubjectState struct {
	Tier     Tier      `json:"tier"`
	Readable bool      `json:"readable"`
	Host     bool      `json:"host,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Since    time.Time `json:"since"`
	Recovery int       `json:"recovery"`
	// ReportedTier/ReportedAt: the last unsuppressed move to a worse tier.
	ReportedTier Tier      `json:"reported_tier"`
	ReportedAt   time.Time `json:"reported_at,omitzero"`
	// EntrySuppressed: whether the event that entered the current tier was
	// suppressed; the paired recovery event inherits it.
	EntrySuppressed bool `json:"entry_suppressed,omitempty"`
	// Last unsuppressed availability events, per kind.
	UnreadableAt time.Time `json:"unreadable_at,omitzero"`
	ReadableAt   time.Time `json:"readable_at,omitzero"`
}

// State is the whole alert state after a sample.
type State struct {
	Time     time.Time               `json:"time"`
	Boot     string                  `json:"boot"`
	Interval time.Duration           `json:"-"` // encoded as "interval" in seconds
	Subjects map[string]SubjectState `json:"subjects"`
	// Stale is set when the previous state was ignored (FR-023); it is not
	// persisted.
	Stale bool `json:"-"`
}

type stateJSON struct {
	Time     time.Time               `json:"time"`
	Boot     string                  `json:"boot"`
	Interval float64                 `json:"interval"` // seconds
	Subjects map[string]SubjectState `json:"subjects"`
}

// MarshalJSON encodes the state interval in seconds (FR-040).
func (s State) MarshalJSON() ([]byte, error) {
	return json.Marshal(stateJSON{Time: s.Time, Boot: s.Boot, Interval: s.Interval.Seconds(), Subjects: s.Subjects})
}

// UnmarshalJSON decodes MarshalJSON's form.
func (s *State) UnmarshalJSON(b []byte) error {
	var j stateJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	// Truncating fractional seconds can shorten the two-interval freshness bound.
	interval := time.Duration(math.Round(j.Interval * float64(time.Second)))
	*s = State{Time: j.Time, Boot: j.Boot, Interval: interval, Subjects: j.Subjects}
	return nil
}

// Event kinds.
const (
	KindTier         = "tier"
	KindAvailability = "availability"
)

// Event is a recorded tier or availability change (data-model.md AlertEvent).
type Event struct {
	Time       time.Time `json:"time"`
	Subject    string    `json:"subject"`
	Kind       string    `json:"kind"`
	From       string    `json:"from"`
	To         string    `json:"to"`
	Value      any       `json:"value,omitempty"`
	Threshold  any       `json:"threshold,omitempty"`
	Suppressed bool      `json:"suppressed"`
}

// IsStale reports whether prev must be ignored for a sample at c (FR-023):
// it comes from another boot, or is older than max(MaxGap, 2 x its interval).
func IsStale(p Params, prev State, c Clock) bool {
	if prev.Time.IsZero() {
		return false
	}
	if prev.Boot != c.Boot || prev.Boot == "" || c.Boot == "" {
		return true // another boot, or a boot that cannot be identified
	}
	bound := p.MaxGap
	if 2*prev.Interval > bound {
		bound = 2 * prev.Interval
	}
	age := c.Now.Sub(prev.Time)
	return age > bound || age < 0
}

// Evaluate applies one sample's observations to prev and returns the new
// state and the events it produced. Subjects absent from obs are dropped.
// It performs no I/O.
func Evaluate(p Params, prev State, obs []Observation, c Clock) (State, []Event) {
	stale := IsStale(p, prev, c)
	old := prev.Subjects
	if stale {
		old = nil
	}
	clear := p.ClearSamples
	if clear < 1 {
		clear = 1
	}
	next := State{Time: c.Now, Boot: c.Boot, Interval: c.Interval, Subjects: map[string]SubjectState{}, Stale: stale}
	var events []Event
	sorted := append([]Observation(nil), obs...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Subject < sorted[j].Subject })
	within := func(t time.Time) bool { return !t.IsZero() && c.Now.Sub(t) < p.Cooldown }
	for _, o := range sorted {
		s, known := old[o.Subject]
		if !known {
			s = SubjectState{Tier: OK, Readable: true, Since: c.Now}
		}
		s.Host = o.Host
		if !o.Readable {
			s.Reason = o.Reason
			s.Recovery = 0
			if s.Readable {
				s.Readable = false
				e := Event{Time: c.Now, Subject: o.Subject, Kind: KindAvailability, From: "readable", To: "unreadable", Suppressed: within(s.UnreadableAt)}
				if !e.Suppressed {
					s.UnreadableAt = c.Now
				}
				events = append(events, e)
			}
			next.Subjects[o.Subject] = s
			continue
		}
		s.Reason = ""
		if !s.Readable {
			s.Readable = true
			e := Event{Time: c.Now, Subject: o.Subject, Kind: KindAvailability, From: "unreadable", To: "readable", Suppressed: within(s.ReadableAt)}
			if !e.Suppressed {
				s.ReadableAt = c.Now
			}
			events = append(events, e)
		}
		target := OK
		switch {
		case o.Cond.Crit:
			target = Critical
		case o.Cond.Warn:
			target = Warning
		}
		switch {
		case target > s.Tier:
			reported := s.ReportedTier
			if !within(s.ReportedAt) {
				reported = OK
				s.ReportedAt = time.Time{}
			}
			supp := !s.ReportedAt.IsZero() && reported >= target
			e := Event{Time: c.Now, Subject: o.Subject, Kind: KindTier, From: s.Tier.String(), To: target.String(),
				Value: o.Value, Threshold: threshold(o, target), Suppressed: supp}
			events = append(events, e)
			if !supp {
				s.ReportedTier, s.ReportedAt = target, c.Now
			}
			s.Tier, s.Since, s.Recovery, s.EntrySuppressed = target, c.Now, 0, supp
		case s.Tier > OK:
			recovered := (s.Tier == Critical && o.Cond.CritClear) || (s.Tier == Warning && o.Cond.WarnClear)
			if !recovered {
				s.Recovery = 0
				break
			}
			s.Recovery++
			if s.Recovery < clear {
				break
			}
			to := OK
			if s.Tier == Critical && !o.Cond.WarnClear {
				to = Warning
			}
			e := Event{Time: c.Now, Subject: o.Subject, Kind: KindTier, From: s.Tier.String(), To: to.String(),
				Value: o.Value, Threshold: threshold(o, s.Tier), Suppressed: s.EntrySuppressed}
			events = append(events, e)
			s.Tier, s.Since, s.Recovery = to, c.Now, 0
		}
		next.Subjects[o.Subject] = s
	}
	return next, events
}

func threshold(o Observation, t Tier) any {
	if t == Critical {
		return o.CritThreshold
	}
	return o.WarnThreshold
}

// Display is a subject's displayed state: its tier, or unknown while
// unreadable (FR-017, FR-021).
func Display(s SubjectState) string {
	if !s.Readable {
		return "unknown"
	}
	return s.Tier.String()
}

// Overall is the overall state (FR-017): the worst tier (retained tiers of
// unreadable subjects count), else unknown if an applicable host metric is
// unreadable, else ok.
func Overall(st State) string {
	worst := OK
	unknown := false
	for _, s := range st.Subjects {
		if s.Tier > worst {
			worst = s.Tier
		}
		if !s.Readable && s.Host {
			unknown = true
		}
	}
	if worst > OK {
		return worst.String()
	}
	if unknown {
		return "unknown"
	}
	return "ok"
}
