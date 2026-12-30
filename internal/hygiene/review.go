package hygiene

import (
	"crypto/sha256"
	"fmt"
	"time"
)

// Observation is internal corroboration from trusted sources only.
// No CLI or filesystem field can assert verified process evidence.
type Observation struct {
	Target, Agent, Project, Session                         string
	RecordProcess, LiveProcess, WorkingTarget, HandleTarget string
	At                                                      time.Time
	Shared                                                  bool
}
type Attribution struct {
	Agent      string `json:"agent"`
	Project    string `json:"project"`
	Session    string `json:"session"`
	Confidence string `json:"confidence"`
	Evidence   string `json:"evidence"`
}

func alias(kind, s string) string {
	return fmt.Sprintf("%s-%x", kind, sha256.Sum256([]byte(s)))[:len(kind)+17]
}

func Attribute(target string, now time.Time, records []Observation) Attribution {
	unknown := Attribution{"unknown", "unknown", "unknown", "unknown", "missing or ambiguous corroboration"}
	var e Observation
	found := false
	for _, record := range records {
		if record.Target == target {
			if found {
				return unknown
			}
			found = true
			e = record
		}
	}
	if !found || target == "" {
		return unknown
	}

	if e.Shared || e.At.IsZero() || now.Before(e.At) || now.Sub(e.At) > time.Minute || e.RecordProcess == "" || e.LiveProcess != e.RecordProcess || e.Agent == "" || e.Project == "" || e.Session == "" {
		return unknown
	}
	evidence := "record + process + working directory"
	if e.WorkingTarget != target {
		if e.HandleTarget != target {
			return unknown
		}
		evidence = "record + process + handle"
	}
	return Attribution{alias("agent", e.Agent), alias("project", e.Project), alias("session", e.Session), "corroborated", evidence}
}

// Attribute associates each ranked file with only its own evidence.
func (r *Inventory) Attribute(records []Observation) {
	for i := range r.Largest {
		x := &r.Largest[i]
		x.Attribution = Attribute(x.ID, r.At, records)
	}
}

func recommend(r Inventory) string {
	if r.Gaps["threshold_not_met"] > 0 {
		return "trigger not met; continue monitoring"
	}
	if !r.Complete {
		return "partial inventory; narrow scope and recheck gaps before local review"
	}
	if r.Groups["cache-or-build-hint"] > 0 {
		return "review cache and build usage locally; verify reproducibility, Git safety and inactivity first"
	}
	return "review largest files locally; preserve active work and backups, confirm ownership and open handles"
}

type Comparison struct {
	Pressure        string `json:"provisional_pressure"`
	Comparable      bool   `json:"comparable"`
	AllocationDelta int64  `json:"allocation_delta_bytes"`
	FreeDelta       int64  `json:"available_delta_bytes"`
	Verified        bool   `json:"verified"`
	Finding         string `json:"finding"`
}

// Aggregate changes cannot establish removals, quarantine or causality.
func Compare(a, b Inventory, claimedAt time.Time) Comparison {
	if !a.Complete || !b.Complete || !a.CapacityKnown || !b.CapacityKnown || a.Identity == "" || a.Identity != b.Identity || a.Total != b.Total ||
		claimedAt.IsZero() || !claimedAt.After(a.At) || !b.CapacityAt.After(claimedAt) ||
		!orderedMeasurements(a.CapacityAt, a.At, b.CapacityAt, b.At) {
		return Comparison{Pressure: "unknown", Finding: "coverage, identity or time uncertain; inspect and repeat"}
	}
	c := Comparison{Comparable: true, FreeDelta: b.Available - a.Available, AllocationDelta: b.Allocated - a.Allocated, Finding: "no matching reduction and space gain; investigate pressure"}
	switch b.Tier {
	case "warning", "critical":
		c.Pressure = "still elevated"
	case "ok":
		c.Pressure = "below alert tier on rescan"
	default:
		c.Pressure = "unknown"
	}
	if c.FreeDelta > 0 && c.AllocationDelta < 0 {
		c.Finding = "reduction and gain observed; removal and cause unknown"
	}
	return c
}
