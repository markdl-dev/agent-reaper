package hygiene

import (
	"testing"
	"time"
)

func TestReviewEvidence(t *testing.T) {
	e := Evidence{RecordOwner: "a", ObservedOwner: "a", RouteOwner: "a", Fresh: true, Idle: true, ProtectedRootsExcluded: true, IdentityUnchanged: true, Complete: true, RouteAuthenticated: true, Authorized: true}
	if e.Withheld() != "" {
		t.Fatal(e.Withheld())
	}
	for i, mutate := range []func(*Evidence){
		func(x *Evidence) { x.RecordOwner = "" },
		func(x *Evidence) { x.ObservedOwner = "b" },
		func(x *Evidence) { x.RouteOwner = "b" },
		func(x *Evidence) { x.Fresh = false },
		func(x *Evidence) { x.Idle = false },
		func(x *Evidence) { x.ProtectedRootsExcluded = false },
		func(x *Evidence) { x.IdentityUnchanged = false },
		func(x *Evidence) { x.Complete = false },
		func(x *Evidence) { x.RouteAuthenticated = false },
		func(x *Evidence) { x.Authorized = false },
		func(x *Evidence) { x.Shared = true },
	} {
		x := e
		mutate(&x)
		if x.Withheld() == "" {
			t.Fatalf("accepted %d", i)
		}
	}
}
func TestReply(t *testing.T) {
	now := time.Now()
	r := Request{Volume: 1, Candidate: "fixture", Baseline: now, Owner: "a", ID: "123", Updated: now, Deadline: now.Add(time.Hour), State: Delivered}
	m := Reply{Owner: "a", ID: "123", State: Acknowledged, Sequence: 1}
	if r.Accept(m, now.Add(time.Second)) {
		t.Fatal("unauthenticated")
	}
	m.Authenticated = true
	m.Owner = "b"
	if r.Accept(m, now.Add(time.Second)) {
		t.Fatal("wrong owner")
	}
	m.Owner = "a"
	m.Sequence = 2
	if r.Accept(m, now.Add(time.Second)) {
		t.Fatal("skipped sequence")
	}
	m.Sequence = 1
	m.ID = "another"
	if r.Accept(m, now.Add(time.Second)) {
		t.Fatal("different request")
	}
	m.ID = r.ID
	if !r.Accept(m, now.Add(time.Second)) || r.Accept(m, now.Add(2*time.Second)) {
		t.Fatal("ack or replay")
	}
	m.Sequence = 2
	m.State = Deferred
	if !r.Accept(m, now.Add(time.Minute)) {
		t.Fatal("defer")
	}
	refusal := r
	m.Sequence = 3
	m.State = Refused
	if !refusal.Accept(m, now.Add(2*time.Minute)) || refusal.FollowUp(now.Add(3*time.Minute)) == "" {
		t.Fatal("refusal")
	}
	m.State = Claimed
	if r.Accept(m, r.Deadline) || r.FollowUp(r.Deadline) == "" || !r.Accept(m, now.Add(2*time.Minute)) {
		t.Fatal("expiry or claim")
	}
	before := Measurement{Candidate: "fixture", Volume: 1, CapacityAt: now.Add(-time.Second), At: now, Allocated: 100, Available: 30, Complete: true}
	after := Measurement{Candidate: "fixture", Volume: 1, CapacityAt: now.Add(150 * time.Second), At: now.Add(3 * time.Minute), Removed: 90, Allocated: 10, Available: 120, Complete: true}
	for i, mutate := range []func(*Measurement){
		func(x *Measurement) { x.Volume++ },
		func(x *Measurement) { x.Candidate = "different" },
		func(x *Measurement) { x.Removed = 0 },
		func(x *Measurement) { x.Removed = 91 },
		func(x *Measurement) { x.At = now },
		func(x *Measurement) { x.CapacityAt = time.Time{} },
		func(x *Measurement) { x.CapacityAt = r.Updated },
		func(x *Measurement) { x.CapacityAt = r.Updated.Add(-time.Second) },
		func(x *Measurement) { x.CapacityAt = x.At.Add(time.Second) },
		func(x *Measurement) { x.Complete = false },
		func(x *Measurement) { x.Available = 30 },
		func(x *Measurement) { x.Available = 20 },
		func(x *Measurement) { x.Allocated = 100 },
		func(x *Measurement) { x.Uncertain = true },
		func(x *Measurement) { x.Quarantined = 90 },
	} {
		x := after
		mutate(&x)
		if r.Assess(before, x).Verified {
			t.Fatalf("false recovery %d", i)
		}
	}
	if v := r.Assess(before, after); !v.Verified || v.FreeDelta != 90 {
		t.Fatalf("%+v", v)
	}
}
