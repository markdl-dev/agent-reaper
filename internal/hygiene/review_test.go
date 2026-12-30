package hygiene

import (
	"testing"
	"time"
)

func TestSweepEvidence(t *testing.T) {
	now := time.Now()
	e := Observation{Target: "a", Agent: "tool", Project: "repo", Session: "session", RecordProcess: "p", LiveProcess: "p", WorkingTarget: "a", At: now}
	if a := Attribute("a", now, []Observation{e}); a.Confidence != "corroborated" || a.Project == "repo" || a.Agent == a.Session {
		t.Fatal(a)
	}
	for _, mutate := range []func(*Observation){func(x *Observation) { x.At = now.Add(-time.Hour) }, func(x *Observation) { x.LiveProcess = "q" }, func(x *Observation) { x.WorkingTarget = "b" }, func(x *Observation) { x.Shared = true }} {
		x := e
		mutate(&x)
		if a := Attribute("a", now, []Observation{x}); a.Session != "unknown" {
			t.Fatal(a)
		}
	}
	if Attribute("a", now, []Observation{e, e}).Agent != "unknown" {
		t.Fatal("ambiguous")
	}
}
func TestSweepComparison(t *testing.T) {
	a := Inventory{Complete: true, Identity: "a", CapacityKnown: true, Total: 100, Available: 20, Allocated: 50, At: time.Now()}
	a.CapacityAt = a.At.Add(-time.Second)
	claim := a.At.Add(500 * time.Millisecond)
	b := a
	b.At = b.At.Add(time.Second)
	b.CapacityAt = b.At
	b.Available += 20
	b.Allocated -= 10
	if c := Compare(a, b, claim); !c.Comparable || c.FreeDelta != 20 || c.AllocationDelta != -10 || c.Verified {
		t.Fatal(c)
	}
	for _, receipt := range []time.Time{{}, a.At.Add(-time.Second), a.At, b.CapacityAt, b.CapacityAt.Add(time.Second)} {
		if c := Compare(a, b, receipt); c.Comparable || c.FreeDelta != 0 || c.AllocationDelta != 0 || c.Pressure != "unknown" {
			t.Fatalf("invalid claim time %v: %+v", receipt, c)
		}
	}
	for _, at := range []time.Time{{}, claim.Add(-time.Nanosecond), claim, a.CapacityAt, a.At, b.At.Add(time.Second)} {
		x := b
		x.CapacityAt = at
		if Compare(a, x, claim).Comparable {
			t.Fatal("unordered capacity", at)
		}
	}
	for _, at := range []time.Time{{}, a.At.Add(time.Second)} {
		x := a
		x.CapacityAt = at
		if Compare(x, b, claim).Comparable {
			t.Fatal("invalid baseline capacity time", at)
		}
	}
	b.Identity = "b"
	if Compare(a, b, claim).Comparable {
		t.Fatal("replacement")
	}
	b.Identity = "a"
	b.Complete = false
	if Compare(a, b, claim).Comparable {
		t.Fatal("partial")
	}
}

func TestSweepPressureRecheck(t *testing.T) {
	a := Inventory{Complete: true, Identity: "a", At: time.Now(), CapacityKnown: true, Total: 100, Available: 4, Allocated: 50, Tier: "critical"}
	a.CapacityAt = a.At.Add(-time.Second)
	claim := a.At.Add(500 * time.Millisecond)
	b := a
	b.At = b.At.Add(time.Minute)
	b.CapacityAt = b.At
	b.Available = 12
	b.Tier = "warning"
	if c := Compare(a, b, claim); c.Pressure != "still elevated" || c.Verified {
		t.Fatal(c)
	}
	b.Tier = "ok"
	b.Available = 20
	b.Allocated = 10
	if c := Compare(a, b, claim); c.Pressure != "below alert tier on rescan" || c.Verified {
		t.Fatal(c)
	}
	b.CapacityKnown = false
	if Compare(a, b, claim).Comparable {
		t.Fatal("unknown capacity")
	}
}

// These are decision inputs only. Never load synthetic approvals or
// authenticated replies through the production command.
func TestSweepReviewDecisions(t *testing.T) {
	now := time.Now()
	target := "fixture"
	owner := Attribute(target, now, []Observation{{
		Target: target, Agent: "tool", Project: "project", Session: "session",
		RecordProcess: "process", LiveProcess: "process", HandleTarget: target, At: now,
	}})
	if owner.Confidence != "corroborated" {
		t.Fatal(owner)
	}
	e := Evidence{RecordOwner: owner.Session, ObservedOwner: owner.Session, Fresh: true, Complete: true, Idle: true, ProtectedRootsExcluded: true, IdentityUnchanged: true}
	if e.Withheld() == "" {
		t.Fatal("no route")
	}
	e.RouteOwner = owner.Session
	e.RouteAuthenticated = true
	if e.Withheld() == "" {
		t.Fatal("no approval")
	}
	e.Authorized = true
	if reason := e.Withheld(); reason != "" {
		t.Fatal(reason)
	}
	r := Request{Volume: 1, Candidate: target, Baseline: now, Owner: owner.Session, ID: "review", Updated: now, Deadline: now.Add(time.Hour), State: Delivered}
	m := Reply{Owner: r.Owner, ID: r.ID, Authenticated: true, Sequence: 1, State: Acknowledged}
	if !r.Accept(m, now.Add(time.Minute)) {
		t.Fatal("ack")
	}
	m.Sequence, m.State = 2, Claimed
	if !r.Accept(m, now.Add(2*time.Minute)) {
		t.Fatal("claim")
	}
	a := Measurement{Volume: 1, Candidate: target, At: now, Available: 20, Allocated: 50, Complete: true}
	a.CapacityAt = a.At.Add(-time.Second)
	b := a
	b.At = now.Add(3 * time.Minute)
	b.CapacityAt = b.At
	b.Available += 30
	b.Allocated -= 30
	if r.Assess(a, b).Verified {
		t.Fatal("unconfirmed removal")
	}
	b.Removed = 30
	if !r.Assess(a, b).Verified {
		t.Fatal("independent measurement")
	}
}
