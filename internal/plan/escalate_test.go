package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

var escNow = time.Date(2026, 11, 29, 12, 30, 0, 0, time.UTC)

type escFixture struct {
	sd   *state.Dir
	l    *audit.Ledger
	src  *Plan
	live map[int]*proc.LiveIdentity
}

func escPolicy(t *testing.T, escalation bool) *policy.Policy {
	t.Helper()
	e := "false"
	if escalation {
		e = "true"
	}
	p, err := policy.Parse([]byte("version = 1\n[cleanup.category.orphans]\nmode = \"apply\"\nescalation = " + e + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// newEscFixture saves an applied cleanup plan with members 100 (root) and
// 101; outcomes are recorded as given.
func newEscFixture(t *testing.T, outcomes map[int]string, ended bool) *escFixture {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, _ := state.Open(d, false)
	store, _ := OpenStore(sd)
	start := time.Unix(1_700_000_000, 0)
	mk := func(pid, ppid int, exe string) Member {
		return Member{Identity: NewIdentity(pid, start, 501, exe, exe, ppid, 100, exe, exe), Category: policy.CategoryOrphans}
	}
	src := &Plan{V: 1, ID: NewID(escNow.Add(-time.Hour)), Kind: KindCleanup, Created: escNow.Add(-time.Hour), Expires: escNow.Add(-45 * time.Minute),
		User: audit.User{UID: 501}, Action: ActionGracefulStop, Wait: Duration(time.Second),
		Trees: []Tree{{Category: policy.CategoryOrphans, Root: 100, Members: []Member{mk(100, 1, "/x/node"), mk(101, 100, "/bin/sleep")}}}}
	_, digest, err := store.Save(src)
	if err != nil {
		t.Fatal(err)
	}
	l := audit.New(sd)
	lg, _ := l.Read()
	exp := src.Expires
	recs := []audit.Record{{Type: audit.TypePlanCreated, Plan: src.ID, Digest: digest, Kind: KindCleanup, Expires: &exp},
		{Type: audit.TypeApplyStarted, Plan: src.ID}}
	for _, m := range src.Trees[0].Members {
		if o, ok := outcomes[m.Identity.PID]; ok {
			recs = append(recs, audit.Record{Type: audit.TypeOutcome, Plan: src.ID, Member: &audit.Member{PID: m.Identity.PID, Category: "orphans"}, Outcome: o})
		}
	}
	if ended {
		recs = append(recs, audit.Record{Type: audit.TypeApplyEnded, Plan: src.ID})
	}
	for _, r := range recs {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	live := map[int]*proc.LiveIdentity{
		100: {PID: 100, PPID: 1, PGID: 100, UID: 501, StartTime: start, Exe: "/x/node", Comm: "/x/node", State: proc.StateSleeping},
		101: {PID: 101, PPID: 100, PGID: 100, UID: 501, StartTime: start, Exe: "/bin/sleep", Comm: "/bin/sleep", State: proc.StateSleeping},
	}
	// Realistic: members recorded done or gone no longer exist.
	for pid, o := range outcomes {
		if o == audit.OutcomeDone || o == audit.OutcomeGone {
			delete(live, pid)
		}
	}
	return &escFixture{sd: sd, l: l, src: src, live: live}
}

func (f *escFixture) escalate(pol *policy.Policy, id string) (*Created, error) {
	return Escalate(f.sd, f.l, EscalateRequest{SourceID: id, Policy: pol, Now: func() time.Time { return escNow }, User: audit.User{UID: 501},
		Identity: func(pid int) (*proc.LiveIdentity, error) {
			if li := f.live[pid]; li != nil {
				c := *li
				return &c, nil
			}
			return nil, proc.ErrGone
		}})
}

func TestEscalateSurvivorsOnly(t *testing.T) {
	f := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDone}, true)
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	p := c.Plan
	if p.Kind != KindEscalation || p.Action != ActionForcedStop || p.SourcePlan != f.src.ID || p.ID == f.src.ID || c.Digest == "" {
		t.Fatalf("escalation plan header = %+v", p)
	}
	if got := p.MemberPIDs(); len(got) != 1 || got[0] != 100 {
		t.Fatalf("members = %v, want [100]", got)
	}
	lg, _ := f.l.Read()
	if pi := lg.Plans()[p.ID]; pi == nil || pi.Kind != KindEscalation || pi.SourcePlan != f.src.ID || pi.Digest != c.Digest {
		t.Fatalf("ledger record = %+v", pi)
	}
}

func TestEscalateRefusals(t *testing.T) {
	refused := func(name string, f *escFixture, pol *policy.Policy, id, want string) {
		t.Helper()
		c, err := f.escalate(pol, id)
		var er *EscalateRefused
		if c != nil || !errors.As(err, &er) || !strings.Contains(er.Reason, want) {
			t.Errorf("%s: c=%v err=%v, want refusal containing %q", name, c != nil, err, want)
			return
		}
		lg, _ := f.l.Read()
		last := lg.Records[len(lg.Records)-1]
		if last.Type != audit.TypePlanRefused || !strings.Contains(last.Reason, "escalation refused") {
			t.Errorf("%s: refusal not recorded: %+v", name, last)
		}
	}
	survived := map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDone}
	f := newEscFixture(t, survived, true)
	refused("not permitted (default)", f, escPolicy(t, false), f.src.ID, "not permitted")
	f = newEscFixture(t, survived, false)
	refused("interrupted/incomplete source", f, escPolicy(t, true), f.src.ID, "no completed apply")
	f = newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeRaced}, true)
	refused("raced tree", f, escPolicy(t, true), f.src.ID, "recorded raced")
	f = newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeIdentityMismatch}, true)
	refused("identity_mismatch tree", f, escPolicy(t, true), f.src.ID, "recorded identity_mismatch")
	f = newEscFixture(t, survived, true)
	f.live[100].StartTime = f.live[100].StartTime.Add(time.Second)
	refused("identity changed", f, escPolicy(t, true), f.src.ID, "identity changed")
	f = newEscFixture(t, survived, true)
	delete(f.live, 100)
	refused("survivor exited", f, escPolicy(t, true), f.src.ID, "exited")
	f = newEscFixture(t, map[int]string{100: audit.OutcomeDone, 101: audit.OutcomeDone}, true)
	refused("no survivors", f, escPolicy(t, true), f.src.ID, "no survivors")
	f = newEscFixture(t, survived, true)
	refused("unknown id", f, escPolicy(t, true), NewID(escNow), "no creation record")
	refused("invalid id", f, escPolicy(t, true), "../x", "invalid plan id")
	// An escalation plan cannot itself be escalated.
	f = newEscFixture(t, survived, true)
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	refused("escalate an escalation", f, escPolicy(t, true), c.Plan.ID, "cannot itself be escalated")
}

// Pass-1 findings (increment C): a survivor reparented to init after its
// planned parent's verified exit is rebased (so apply accepts it); any other
// ancestry change excludes it; an unavailable capability is refused.
func TestEscalateReparentAndCapability(t *testing.T) {
	f := newEscFixture(t, map[int]string{100: audit.OutcomeDone, 101: audit.OutcomeSurvived}, true)
	delete(f.live, 100)
	f.live[101].PPID = 1
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m := c.Plan.Trees[0].Members; len(m) != 1 || m[0].Identity.PID != 101 || m[0].Identity.PPID != 1 {
		t.Fatalf("rebased members = %+v", m)
	}
	// Parent recorded done but still the same live process: not a verified exit.
	g := newEscFixture(t, map[int]string{100: audit.OutcomeDone, 101: audit.OutcomeSurvived}, true)
	g.live[100] = &proc.LiveIdentity{PID: 100, PPID: 1, PGID: 100, UID: 501, StartTime: time.Unix(1_700_000_000, 0), Exe: "/x/node", Comm: "/x/node", State: proc.StateSleeping}
	g.live[101].PPID = 1
	if c, err := g.escalate(escPolicy(t, true), g.src.ID); c != nil || err == nil || !strings.Contains(err.Error(), "parent changed") {
		t.Fatalf("unverified reparent: c=%v err=%v", c != nil, err)
	}
	// Reparented to an unrelated process: excluded.
	h := newEscFixture(t, map[int]string{100: audit.OutcomeDone, 101: audit.OutcomeSurvived}, true)
	delete(h.live, 100)
	h.live[101].PPID = 4242
	if c, err := h.escalate(escPolicy(t, true), h.src.ID); c != nil || err == nil || !strings.Contains(err.Error(), "parent changed") {
		t.Fatalf("foreign reparent: c=%v err=%v", c != nil, err)
	}
	// Capability unavailable: recorded refusal.
	k := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived}, true)
	_, err = Escalate(k.sd, k.l, EscalateRequest{SourceID: k.src.ID, Policy: escPolicy(t, true), Now: func() time.Time { return escNow },
		Identity: func(int) (*proc.LiveIdentity, error) { return nil, proc.ErrGone }, Capability: func() error { return errors.New("program-replacement watching is unavailable") }})
	var er *EscalateRefused
	if !errors.As(err, &er) || !strings.Contains(er.Reason, "capability unavailable") {
		t.Fatalf("capability: %v", err)
	}
	lg, _ := k.l.Read()
	if last := lg.Records[len(lg.Records)-1]; last.Type != audit.TypePlanRefused {
		t.Fatalf("capability refusal not recorded: %+v", last)
	}
}

// Pass-2 findings (increment C): escalation trees are rooted at their first
// member after filtering; independent survivors become separate trees; the
// reconciliation count is reported.
func TestEscalateRerootsAndReportsReconciled(t *testing.T) {
	f := newEscFixture(t, map[int]string{100: audit.OutcomeDone, 101: audit.OutcomeSurvived}, true)
	delete(f.live, 100)
	f.live[101].PPID = 1
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range c.Plan.Trees {
		if len(tr.Members) == 0 || tr.Root != tr.Members[0].Identity.PID {
			t.Fatalf("tree root %d is not its first member: %+v", tr.Root, tr.Members)
		}
	}
	if c.Plan.Trees[0].Root != 101 {
		t.Fatalf("root = %d, want 101", c.Plan.Trees[0].Root)
	}
	// Two reparented siblings become two trees; a survivor child joins its
	// surviving parent's tree.
	tr := reroot(Tree{Category: policy.CategoryOrphans, Root: 100, Members: []Member{
		{Identity: Identity{PID: 101, PPID: 1}}, {Identity: Identity{PID: 102, PPID: 1}}, {Identity: Identity{PID: 103, PPID: 101}}}})
	if len(tr) != 2 || tr[0].Root != 101 || len(tr[0].Members) != 2 || tr[1].Root != 102 {
		t.Fatalf("reroot = %+v", tr)
	}
	// Reconciliation count.
	g := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDone}, true)
	lg, _ := g.l.Read()
	exp := escNow.Add(time.Hour)
	other := NewID(escNow.Add(-time.Minute))
	_ = g.l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: other, Digest: strings.Repeat("c", 64), Kind: KindCleanup, Expires: &exp})
	_ = g.l.Append(lg, audit.Record{Type: audit.TypeApplyStarted, Plan: other})
	c, err = g.escalate(escPolicy(t, true), g.src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Reconciled != 1 {
		t.Fatalf("Reconciled = %d, want 1", c.Reconciled)
	}
}

// Pass-3 finding (increment C): a survivor with a live descendant that is not
// part of the escalation (e.g. recorded denied) is excluded with a reason.
func TestEscalateExcludesSurvivorWithLiveOmittedDescendant(t *testing.T) {
	f := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDenied}, true)
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	var er *EscalateRefused
	if c != nil || !errors.As(err, &er) || !strings.Contains(er.Reason, "descendant 101") {
		t.Fatalf("c=%v err=%v", c != nil, err)
	}
	// Control: the descendant really exited (done and gone) → parent escalated.
	g := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDone}, true)
	c, err = g.escalate(escPolicy(t, true), g.src.ID)
	if err != nil || len(c.Plan.MemberPIDs()) != 1 || c.Plan.MemberPIDs()[0] != 100 {
		t.Fatalf("control: c=%v err=%v", c, err)
	}
}

// Pass-4 finding (increment C): an omitted descendant recorded denied that
// has actually exited does not block its surviving ancestor.
func TestEscalateOmittedDescendantExitedIsNotBlocking(t *testing.T) {
	f := newEscFixture(t, map[int]string{100: audit.OutcomeSurvived, 101: audit.OutcomeDenied}, true)
	delete(f.live, 101) // the denied child has since exited
	c, err := f.escalate(escPolicy(t, true), f.src.ID)
	if err != nil || len(c.Plan.MemberPIDs()) != 1 || c.Plan.MemberPIDs()[0] != 100 {
		t.Fatalf("c=%v err=%v", c, err)
	}
}

// Pass-5 finding (increment C): escalation trees are sorted by root pid even
// when re-rooting promotes a higher-pid survivor.
func TestEscalateTreesSortedByRoot(t *testing.T) {
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, _ := state.Open(d, false)
	store, _ := OpenStore(sd)
	start := time.Unix(1_700_000_000, 0)
	mk := func(pid, ppid int) Member {
		return Member{Identity: NewIdentity(pid, start, 501, "/x/n", "/x/n", ppid, pid, "/x/n", "/x/n"), Category: policy.CategoryOrphans}
	}
	src := &Plan{V: 1, ID: NewID(escNow.Add(-time.Hour)), Kind: KindCleanup, Created: escNow.Add(-time.Hour), Expires: escNow.Add(-50 * time.Minute),
		User: audit.User{UID: 501}, Action: ActionGracefulStop, Wait: Duration(time.Second), Trees: []Tree{
			{Category: policy.CategoryOrphans, Root: 100, Members: []Member{mk(100, 1), mk(500, 100)}},
			{Category: policy.CategoryOrphans, Root: 200, Members: []Member{mk(200, 1)}}}}
	src.Trees[0].Members[1].Identity.PGID = 500
	_, digest, _ := store.Save(src)
	l := audit.New(sd)
	lg, _ := l.Read()
	exp := src.Expires
	m := func(pid int) *audit.Member { return &audit.Member{PID: pid, Category: "orphans"} }
	for _, r := range []audit.Record{{Type: audit.TypePlanCreated, Plan: src.ID, Digest: digest, Kind: KindCleanup, Expires: &exp},
		{Type: audit.TypeApplyStarted, Plan: src.ID},
		{Type: audit.TypeOutcome, Plan: src.ID, Member: m(100), Outcome: audit.OutcomeDone},
		{Type: audit.TypeOutcome, Plan: src.ID, Member: m(500), Outcome: audit.OutcomeSurvived},
		{Type: audit.TypeOutcome, Plan: src.ID, Member: m(200), Outcome: audit.OutcomeSurvived},
		{Type: audit.TypeApplyEnded, Plan: src.ID}} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	live := map[int]*proc.LiveIdentity{
		500: {PID: 500, PPID: 1, PGID: 500, UID: 501, StartTime: start, Exe: "/x/n", Comm: "/x/n", State: proc.StateSleeping},
		200: {PID: 200, PPID: 1, PGID: 200, UID: 501, StartTime: start, Exe: "/x/n", Comm: "/x/n", State: proc.StateSleeping},
	}
	c, err := Escalate(sd, l, EscalateRequest{SourceID: src.ID, Policy: escPolicy(t, true), Now: func() time.Time { return escNow },
		Identity: func(pid int) (*proc.LiveIdentity, error) {
			if li := live[pid]; li != nil {
				cp := *li
				return &cp, nil
			}
			return nil, proc.ErrGone
		}})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Plan.Trees) != 2 || c.Plan.Trees[0].Root != 200 || c.Plan.Trees[1].Root != 500 {
		t.Fatalf("roots = %v", []int{c.Plan.Trees[0].Root, c.Plan.Trees[1].Root})
	}
}
