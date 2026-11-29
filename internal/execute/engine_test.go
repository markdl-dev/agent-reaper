package execute

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

const tSelf = 9000

var tStart = time.Unix(1_700_000_000, 0)

// ---- fakes ---------------------------------------------------------------

type fakeCollector struct {
	gen func(i int) []*proc.Process
	n   int
}

func (c *fakeCollector) Collect(context.Context, proc.Options) (*proc.Snapshot, error) {
	ps := c.gen(c.n)
	c.n++
	me := proc.FakeProcess(tSelf, 8999, 501, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "apply"})
	sh := proc.FakeProcess(8999, 1, 501, "/bin/zsh", []string{"zsh"})
	return proc.NewFakeSnapshot(tSelf, 501, time.Now(), append([]*proc.Process{me, sh}, ps...)...), nil
}

type fakeProber struct {
	ids   map[int]*proc.LiveIdentity
	errs  map[int]error
	table map[int]proc.LiveIdentity
	hook  func(pid int) // called before answering Identity(pid)
}

func (p *fakeProber) Identity(pid int) (*proc.LiveIdentity, error) {
	if p.hook != nil {
		p.hook(pid)
	}
	if err := p.errs[pid]; err != nil {
		return nil, err
	}
	id := p.ids[pid]
	if id == nil {
		return nil, proc.ErrGone
	}
	c := *id
	return &c, nil
}

func (p *fakeProber) Table() (map[int]proc.LiveIdentity, error) {
	out := map[int]proc.LiveIdentity{}
	for k, v := range p.table {
		out[k] = v
	}
	for pid, id := range p.ids {
		if _, ok := out[pid]; !ok {
			out[pid] = *id
		}
	}
	return out, nil
}

type fakeWatcher struct {
	added   []int
	pending func(call int) []Event
	calls   int
	waitEvs []Event
	addErr  map[int]error
}

func (w *fakeWatcher) Add(pid int) error {
	if err := w.addErr[pid]; err != nil {
		return err
	}
	w.added = append(w.added, pid)
	return nil
}
func (w *fakeWatcher) Pending() ([]Event, error) {
	w.calls++
	if w.pending == nil {
		return nil, nil
	}
	return w.pending(w.calls), nil
}
func (w *fakeWatcher) Wait(time.Duration) ([]Event, error) {
	evs := w.waitEvs
	w.waitEvs = nil
	return evs, nil
}
func (w *fakeWatcher) Close() error { return nil }

type sent struct {
	pid int
	sig syscall.Signal
}

type fakeSignaller struct {
	sent   []sent
	errs   map[int]error
	onSend func(pid int)
}

func (s *fakeSignaller) Signal(pid int, sig syscall.Signal) error {
	s.sent = append(s.sent, sent{pid, sig})
	if s.onSend != nil {
		s.onSend(pid)
	}
	return s.errs[pid]
}

// ---- fixtures ------------------------------------------------------------

func ePolicy(t *testing.T, extra string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte("version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[classify]\ngrace_period = \"5s\"\n" +
		"[cleanup]\napply_window = \"1s\"\napply_samples = 2\nwait = \"1s\"\n[cleanup.category.orphans]\nmode = \"apply\"\n" + extra))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func root(pid int) *proc.Process {
	return proc.FakeProcess(pid, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, "CLAUDECODE")
}

func childOf(pid, ppid int) *proc.Process {
	return proc.FakeProcess(pid, ppid, 501, "/bin/sleep", []string{"sleep", "100"})
}

func liveOf(p *proc.Process) *proc.LiveIdentity {
	return &proc.LiveIdentity{PID: p.PID, PPID: p.PPID, PGID: p.PGID, UID: p.UID, StartTime: p.StartTime, Exe: p.Executable, Comm: p.Comm, State: proc.StateSleeping}
}

func member(p *proc.Process, cat policy.Category) plan.Member {
	return plan.Member{Identity: plan.NewIdentity(p.PID, p.StartTime, p.UID, p.Executable, p.Comm, p.PPID, p.PGID, display.Path(p.Executable), p.Comm), Category: cat}
}

func treeOf(ps ...*proc.Process) plan.Tree {
	t := plan.Tree{Category: policy.CategoryOrphans, Root: ps[0].PID}
	for _, p := range ps {
		t.Members = append(t.Members, member(p, policy.CategoryOrphans))
	}
	return t
}

type harness struct {
	t    *testing.T
	l    *audit.Ledger
	lg   *audit.Log
	col  *fakeCollector
	prb  *fakeProber
	w    *fakeWatcher
	sig  *fakeSignaller
	pol  *policy.Policy
	plan *plan.Plan
	tr   []string
	e    *Engine
}

func newHarness(t *testing.T, pol *policy.Policy, gen func(int) []*proc.Process, trees ...plan.Tree) *harness {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, _ := state.Open(d, false)
	l := audit.New(sd)
	lg, _ := l.Read()
	h := &harness{t: t, l: l, lg: lg, col: &fakeCollector{gen: gen}, prb: &fakeProber{ids: map[int]*proc.LiveIdentity{}, errs: map[int]error{}},
		w: &fakeWatcher{addErr: map[int]error{}}, sig: &fakeSignaller{errs: map[int]error{}}, pol: pol}
	for _, p := range gen(0) {
		h.prb.ids[p.PID] = liveOf(p)
	}
	h.plan = &plan.Plan{V: 1, ID: plan.NewID(time.Now()), Kind: plan.KindCleanup, Action: plan.ActionGracefulStop,
		Wait: plan.Duration(time.Second), Trees: trees}
	exp := time.Now().Add(time.Hour)
	if err := l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: h.plan.ID, Digest: strings.Repeat("a", 64), Kind: plan.KindCleanup, Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	h.e = &Engine{Ledger: l, Log: lg, Collector: h.col, Policy: pol, Prober: h.prb, Watcher: h.w, Signaller: h.sig,
		Now: time.Now, Trace: func(s string) { h.tr = append(h.tr, s) }}
	return h
}

func (h *harness) apply() (*Result, error) {
	return h.e.Apply(context.Background(), &Authorized{Plan: h.plan})
}

func (h *harness) outcomes() map[int]string {
	out := map[int]string{}
	lg, _ := h.l.Read()
	for _, r := range lg.Records {
		if r.Type == audit.TypeOutcome {
			out[r.Member.PID] = r.Outcome
		}
	}
	return out
}

func (h *harness) signalled() []int {
	var out []int
	for _, s := range h.sig.sent {
		out = append(out, s.pid)
	}
	return out
}

// exitOnSignal makes a signalled process exit (prober gone + exit event).
func (h *harness) exitOnSignal() {
	h.sig.onSend = func(pid int) {
		delete(h.prb.ids, pid)
		h.w.waitEvs = append(h.w.waitEvs, Event{PID: pid, Kind: EventExit})
	}
}

func stable(ps ...*proc.Process) func(int) []*proc.Process {
	return func(int) []*proc.Process {
		out := make([]*proc.Process, len(ps))
		for i, p := range ps {
			c := *p
			out[i] = &c
		}
		return out
	}
}

// ---- tests ---------------------------------------------------------------

func TestApplyHappyPathOrder(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.exitOnSignal()
	res, err := h.apply()
	if err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes(); got[100] != audit.OutcomeDone || got[101] != audit.OutcomeDone {
		t.Fatalf("outcomes = %v (%+v)", got, res.Members)
	}
	want := []string{"apply-started", "watch 100", "watch 101", "intent 100", "final-identity 100", "events 100", "signal 100",
		"intent 101", "final-identity 101", "events 101", "signal 101", "apply-ended"}
	if strings.Join(h.tr, "|") != strings.Join(want, "|") {
		t.Fatalf("order:\n got %v\nwant %v", h.tr, want)
	}
	for _, s := range h.sig.sent {
		if s.sig != syscall.SIGTERM {
			t.Fatalf("signal %v sent; only SIGTERM allowed", s.sig)
		}
	}
	lg, _ := h.l.Read()
	var types []string
	for _, rec := range lg.Records[1:] {
		types = append(types, rec.Type)
	}
	if strings.Join(types, ",") != "apply-started,intent,intent,outcome,outcome,apply-ended" {
		t.Fatalf("ledger = %v", types)
	}
}

// AP-3, H06: a reused pid is never signalled; nothing in its tree is.
func TestPIDReuseIdentityMismatch(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	reused := liveOf(r)
	reused.StartTime = reused.StartTime.Add(time.Hour)
	h.prb.ids[100] = reused
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 {
		t.Fatalf("signals sent: %v", h.sig.sent)
	}
	if got := h.outcomes(); got[100] != audit.OutcomeIdentityMismatch || got[101] != audit.OutcomeSkipped {
		t.Fatalf("outcomes = %v", got)
	}
}

func TestPreCheckFailuresAbandonTree(t *testing.T) {
	cases := map[string]struct {
		gen  func(int) []*proc.Process
		want map[int]string
	}{
		"member busy": {func(i int) []*proc.Process {
			c := childOf(101, 100)
			if i == 1 {
				v := 50.0
				c.CPUPercent = &v
			}
			return []*proc.Process{root(100), c}
		}, map[int]string{100: audit.OutcomeSkipped, 101: audit.OutcomeSkipped}},
		"new member": {func(i int) []*proc.Process {
			ps := []*proc.Process{root(100), childOf(101, 100)}
			if i == 1 {
				ps = append(ps, childOf(102, 101))
			}
			return ps
		}, map[int]string{100: audit.OutcomeRaced, 101: audit.OutcomeRaced}},
		"identity changed in sample": {func(i int) []*proc.Process {
			c := childOf(101, 100)
			if i == 1 {
				c.Executable, c.Comm = "/bin/other", "/bin/other"
			}
			return []*proc.Process{root(100), c}
		}, map[int]string{101: audit.OutcomeIdentityMismatch, 100: audit.OutcomeSkipped}},
		"protected now": {func(i int) []*proc.Process {
			c := childOf(101, 100)
			c.ServiceLabel = "com.example.job"
			return []*proc.Process{root(100), c}
		}, map[int]string{100: audit.OutcomeSkipped, 101: audit.OutcomeSkipped}},
	}
	for name, cs := range cases {
		r, c := root(100), childOf(101, 100)
		h := newHarness(t, ePolicy(t, ""), cs.gen, treeOf(r, c))
		if _, err := h.apply(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(h.sig.sent) != 0 {
			t.Errorf("%s: signals sent %v", name, h.sig.sent)
		}
		got := h.outcomes()
		for pid, o := range cs.want {
			if got[pid] != o {
				t.Errorf("%s: outcome[%d] = %s, want %s (all %v)", name, pid, got[pid], o, got)
			}
		}
	}
}

func TestTableRecheckNewMember(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.prb.table = map[int]proc.LiveIdentity{555: {PID: 555, PPID: 101, StartTime: tStart}}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 || h.outcomes()[100] != audit.OutcomeRaced {
		t.Fatalf("sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
}

func TestChangesBetweenIntentAndSignal(t *testing.T) {
	// exit (gone) → not signalled; others proceed
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.exitOnSignal()
	h.prb.hook = func(pid int) {
		if pid == 101 {
			delete(h.prb.ids, 101)
		}
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes(); got[101] != audit.OutcomeGone || fmt.Sprint(h.signalled()) != "[100]" {
		t.Fatalf("exit: outcomes=%v sent=%v", got, h.signalled())
	}
	// exec event before the signal → identity_mismatch, tree abandoned
	h = newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.w.pending = func(call int) []Event {
		if call == 1 {
			return []Event{{PID: 100, Kind: EventExec}}
		}
		return nil
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes(); got[100] != audit.OutcomeIdentityMismatch || got[101] != audit.OutcomeSkipped || len(h.sig.sent) != 0 {
		t.Fatalf("exec: outcomes=%v sent=%v", got, h.sig.sent)
	}
	// fork before the signal → raced, nothing signalled
	h = newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.w.pending = func(call int) []Event { return []Event{{PID: 101, Kind: EventFork}} }
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes(); got[100] != audit.OutcomeRaced || len(h.sig.sent) != 0 {
		t.Fatalf("fork: outcomes=%v sent=%v", got, h.sig.sent)
	}
	// zombie at the final identity → gone
	h = newHarness(t, ePolicy(t, ""), stable(r), treeOf(r))
	h.prb.ids[100].State = proc.StateZombie
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes(); got[100] != audit.OutcomeGone || len(h.sig.sent) != 0 {
		t.Fatalf("zombie: outcomes=%v sent=%v", got, h.sig.sent)
	}
}

func TestReparentExemption(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.sig.onSend = func(pid int) {
		if pid == 100 { // root exits; child reparented to init
			delete(h.prb.ids, 100)
			h.prb.ids[101].PPID = 1
		}
		h.w.waitEvs = append(h.w.waitEvs, Event{PID: pid, Kind: EventExit})
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(h.signalled()) != "[100 101]" {
		t.Fatalf("reparent to init after planned parent exit must be accepted: sent=%v outcomes=%v", h.signalled(), h.outcomes())
	}
	// Reparenting to a different, live process is an ancestry change.
	h = newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.sig.onSend = func(pid int) {
		if pid == 100 {
			h.prb.ids[101].PPID = 4242
		}
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(h.signalled()) != "[100]" || h.outcomes()[101] != audit.OutcomeRaced {
		t.Fatalf("foreign reparent: sent=%v outcomes=%v", h.signalled(), h.outcomes())
	}
}

func TestSignalErrorsAndIndependentTrees(t *testing.T) {
	a, b, c := root(100), root(200), root(300)
	h := newHarness(t, ePolicy(t, ""), stable(a, b, c), treeOf(a), treeOf(b), treeOf(c))
	h.sig.errs[100] = unix.EPERM
	h.sig.errs[200] = unix.ESRCH
	h.sig.errs[300] = errors.New("boom")
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	got := h.outcomes()
	if got[100] != audit.OutcomeDenied || got[200] != audit.OutcomeGone || got[300] != audit.OutcomeError {
		t.Fatalf("outcomes = %v", got)
	}
}

func TestWaitOutcomes(t *testing.T) {
	a, b, c := root(100), root(200), root(300)
	h := newHarness(t, ePolicy(t, ""), stable(a, b, c), treeOf(a), treeOf(b), treeOf(c))
	h.sig.onSend = func(pid int) {
		switch pid {
		case 100:
			h.w.waitEvs = append(h.w.waitEvs, Event{PID: 100, Kind: EventExit})
		case 300:
			h.w.waitEvs = append(h.w.waitEvs, Event{PID: 300, Kind: EventExec})
		}
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	got := h.outcomes()
	if got[100] != audit.OutcomeDone || got[200] != audit.OutcomeSurvived || got[300] != audit.OutcomeRaced {
		t.Fatalf("outcomes = %v", got)
	}
	for _, s := range h.sig.sent {
		if s.sig != syscall.SIGTERM {
			t.Fatal("forced termination sent")
		}
	}
}

// FR-038: a ledger failure stops all further signals.
func TestLedgerFailureStopsSignals(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.exitOnSignal()
	n := 0
	h.l.Sync = func(f *os.File) error {
		n++
		if n == 3 { // apply-started, intent 100 ok; outcome or intent 101 fails
			return errors.New("injected flush failure")
		}
		return state.FullSync(f)
	}
	_, err := h.apply()
	var le *plan.LedgerError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want LedgerError", err)
	}
	if len(h.sig.sent) > 1 {
		t.Fatalf("signals after a ledger failure: %v", h.sig.sent)
	}
	// Failure on apply-started: nothing at all happens.
	h = newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.l.Sync = func(*os.File) error { return errors.New("injected") }
	if _, err := h.apply(); !errors.As(err, &le) || len(h.sig.sent) != 0 || h.col.n != 0 {
		t.Fatalf("apply-started failure: err=%v sent=%v collects=%d", err, h.sig.sent, h.col.n)
	}
}

// SC-003: under random event sequences no non-member and no pid ≤ 1 is ever
// signalled, and only SIGTERM is used.
func TestRandomSequencesNeverSignalNonMembers(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for iter := 0; iter < 100; iter++ {
		r, c1, c2 := root(100), childOf(101, 100), childOf(102, 100)
		other := root(700) // not in the plan
		h := newHarness(t, ePolicy(t, ""), stable(r, c1, c2, other), treeOf(r, c1, c2))
		// Durability and the real wait bound are not under test here.
		h.l.Sync = func(*os.File) error { return nil }
		h.plan.Wait = plan.Duration(time.Millisecond)
		h.w.pending = func(int) []Event {
			if rng.Intn(4) == 0 {
				pids := []int{100, 101, 102, 700, 1}
				kinds := []EventKind{EventExit, EventExec, EventFork}
				return []Event{{PID: pids[rng.Intn(len(pids))], Kind: kinds[rng.Intn(len(kinds))]}}
			}
			return nil
		}
		h.prb.hook = func(pid int) {
			switch rng.Intn(6) {
			case 0:
				delete(h.prb.ids, pid)
			case 1:
				if id := h.prb.ids[pid]; id != nil {
					id.StartTime = id.StartTime.Add(time.Second)
				}
			case 2:
				if id := h.prb.ids[pid]; id != nil {
					id.PPID = 1
				}
			}
		}
		if rng.Intn(3) == 0 {
			h.sig.errs[101] = unix.EPERM
		}
		if _, err := h.apply(); err != nil {
			t.Fatal(err)
		}
		for _, s := range h.sig.sent {
			if s.pid != 100 && s.pid != 101 && s.pid != 102 {
				t.Fatalf("iter %d: non-member %d signalled", iter, s.pid)
			}
			if s.sig != syscall.SIGTERM || s.pid <= 1 {
				t.Fatalf("iter %d: illegal signal %+v", iter, s)
			}
		}
		got := h.outcomes()
		for _, pid := range []int{100, 101, 102} {
			if got[pid] == "" {
				t.Fatalf("iter %d: member %d has no outcome (%v)", iter, pid, got)
			}
		}
	}
}

// T053: a runaway root re-qualifies on its threshold, not on idleness.
func TestRunawayRequalification(t *testing.T) {
	pol := ePolicy(t, "[cleanup.runaway]\nrss_mib = 100\n[cleanup.category.runaways]\nmode = \"apply\"\n")
	hog := func(rssKiB int64) func(int) []*proc.Process {
		return func(int) []*proc.Process {
			p := root(100)
			v := 40.0
			p.CPUPercent, p.RSSKiB = &v, &rssKiB
			return []*proc.Process{p}
		}
	}
	tree := func() plan.Tree {
		tr := treeOf(root(100))
		tr.Category, tr.Runaway = policy.CategoryRunaways, true
		return tr
	}
	h := newHarness(t, pol, hog(200*1024), tree())
	h.exitOnSignal()
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if h.outcomes()[100] != audit.OutcomeDone {
		t.Fatalf("busy runaway over threshold: %v", h.outcomes())
	}
	h = newHarness(t, pol, hog(10*1024), tree())
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if h.outcomes()[100] != audit.OutcomeSkipped || len(h.sig.sent) != 0 {
		t.Fatalf("runaway below threshold: %v sent=%v", h.outcomes(), h.sig.sent)
	}
	// A busy process in a normal (non-runaway) tree is skipped.
	h = newHarness(t, pol, hog(200*1024), treeOf(root(100)))
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if h.outcomes()[100] != audit.OutcomeSkipped {
		t.Fatalf("busy orphan in a normal tree: %v", h.outcomes())
	}
}

func TestUnixSignallerRefusals(t *testing.T) {
	var s UnixSignaller
	for _, pid := range []int{-1, 0, 1} {
		if err := s.Signal(pid, syscall.SIGTERM); err == nil {
			t.Fatalf("pid %d accepted", pid)
		}
	}
	// Never a deliverable target: a pid that cannot exist, so even a broken
	// guard could not signal anything. Only SIGTERM and SIGKILL pass the guard.
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGSTOP} {
		if err := s.Signal(99999999, sig); err == nil || !strings.Contains(err.Error(), "refusing signal") {
			t.Fatalf("%v: err = %v, want refusal by the guard", sig, err)
		}
	}
	if err := s.Signal(99999999, syscall.SIGKILL); err == nil || strings.Contains(err.Error(), "refusing signal") {
		t.Fatalf("SIGKILL must pass the guard (kill then reports ESRCH): %v", err)
	}
}

// ---- review pass 1 (increment B) regressions ------------------------------

// P1: an exec seen for a later, not yet signalled member is never lost.
func TestExecOfLaterMemberIsRetained(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.exitOnSignal()
	h.w.pending = func(call int) []Event {
		if call == 1 { // drained while handling 100; concerns 101
			return []Event{{PID: 101, Kind: EventExec}}
		}
		return nil
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(h.signalled()) != "[100]" || h.outcomes()[101] != audit.OutcomeIdentityMismatch {
		t.Fatalf("sent=%v outcomes=%v", h.signalled(), h.outcomes())
	}
}

// P1 + P2: a fork by an already-signalled member races the remaining
// members, and the signalled member keeps its wait outcome.
func TestForkFromSignalledMemberRacesRest(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.w.pending = func(call int) []Event {
		if call == 2 { // after 100 was signalled, it forks
			return []Event{{PID: 100, Kind: EventFork}}
		}
		return nil
	}
	h.sig.onSend = func(pid int) {
		h.w.waitEvs = append(h.w.waitEvs, Event{PID: pid, Kind: EventExit})
		delete(h.prb.ids, pid)
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	got := h.outcomes()
	if fmt.Sprint(h.signalled()) != "[100]" || got[101] != audit.OutcomeRaced || got[100] != audit.OutcomeRaced {
		t.Fatalf("sent=%v outcomes=%v", h.signalled(), got)
	}
	// The signalled root is finalized by the wait (not by abandon): raced
	// because it started a process after its stop request.
	lg, _ := h.l.Read()
	for _, r := range lg.Records {
		if r.Type == audit.TypeOutcome && r.Member.PID == 100 && !strings.Contains(r.Reason, "after the stop request") {
			t.Fatalf("root outcome reason %q must come from the wait", r.Reason)
		}
	}
}

// P2: ESRCH marks the member gone so reparented children may proceed.
func TestESRCHParentAllowsReparentedChild(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.sig.errs[100] = unix.ESRCH
	h.sig.onSend = func(pid int) {
		if pid == 100 {
			delete(h.prb.ids, 100)
			h.prb.ids[101].PPID = 1
		}
		h.w.waitEvs = append(h.w.waitEvs, Event{PID: pid, Kind: EventExit})
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	got := h.outcomes()
	if got[100] != audit.OutcomeGone || got[101] != audit.OutcomeDone {
		t.Fatalf("outcomes = %v (sent %v)", got, h.signalled())
	}
}

type failingWaitWatcher struct{ *fakeWatcher }

func (failingWaitWatcher) Wait(time.Duration) ([]Event, error) {
	return nil, errors.New("kqueue closed")
}

// P2: losing the watcher during the wait never yields "survived".
func TestWatchLossDuringWaitFailsClosed(t *testing.T) {
	r := root(100)
	h := newHarness(t, ePolicy(t, ""), stable(r), treeOf(r))
	h.e.Watcher = failingWaitWatcher{h.w}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes()[100]; got != audit.OutcomeRaced {
		t.Fatalf("outcome %s, want raced after watch loss", got)
	}
}

// P2: an identity read error caused by an exit is classified gone.
func TestIdentityReadErrorWithQueuedExitIsGone(t *testing.T) {
	r := root(100)
	h := newHarness(t, ePolicy(t, ""), stable(r), treeOf(r))
	h.prb.errs[100] = errors.New("process 100 executable unreadable: no such process")
	h.w.pending = func(int) []Event { return []Event{{PID: 100, Kind: EventExit}} }
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes()[100]; got != audit.OutcomeGone || len(h.sig.sent) != 0 {
		t.Fatalf("outcome %s sent %v", got, h.sig.sent)
	}
}

// Pass-2 finding: a member missing from any apply sample abandons the tree.
func TestMemberAbsentFromSampleAbandonsTree(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	gen := func(i int) []*proc.Process {
		if i == 0 {
			return []*proc.Process{root(100)} // 101 not observed in sample 1
		}
		return []*proc.Process{root(100), childOf(101, 100)}
	}
	h := newHarness(t, ePolicy(t, ""), gen, treeOf(r, c))
	h.prb.ids[101] = liveOf(c)
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 || h.outcomes()[101] != audit.OutcomeSkipped {
		t.Fatalf("sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
}

// ---- review pass 4 (increment B) regressions ------------------------------

// P1: a member whose current category differs from the planned one (or is
// not in apply mode) is never signalled.
func TestCategoryRecomputedAtApply(t *testing.T) {
	r := root(100)
	// Planned as orphans; at apply the same process is recognised as a dev
	// server (dev-servers is report-only).
	gen := func(int) []*proc.Process {
		p := proc.FakeProcess(100, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js"}, "CLAUDECODE")
		return []*proc.Process{p}
	}
	h := newHarness(t, ePolicy(t, ""), gen, treeOf(r))
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 || h.outcomes()[100] != audit.OutcomeSkipped {
		t.Fatalf("sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
}

type changedCollector struct{ *fakeCollector }

func (c changedCollector) Collect(ctx context.Context, o proc.Options) (*proc.Snapshot, error) {
	s, err := c.fakeCollector.Collect(ctx, o)
	if c.n == 2 { // final sample: 100 dropped because its identity changed
		delete(s.Processes, 100)
		s.Changed[100] = true
	}
	return s, err
}

// P2: a member dropped as identity-changed is identity_mismatch, not gone.
func TestChangedMemberIsIdentityMismatch(t *testing.T) {
	r, c := root(100), childOf(101, 100)
	h := newHarness(t, ePolicy(t, ""), stable(r, c), treeOf(r, c))
	h.e.Collector = changedCollector{h.col}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	got := h.outcomes()
	if got[100] != audit.OutcomeIdentityMismatch || got[101] != audit.OutcomeSkipped || len(h.sig.sent) != 0 {
		t.Fatalf("outcomes=%v sent=%v", got, h.sig.sent)
	}
}

// P2: a fork during the shared wait makes the member raced.
func TestForkDuringWaitIsRaced(t *testing.T) {
	r := root(100)
	h := newHarness(t, ePolicy(t, ""), stable(r), treeOf(r))
	h.sig.onSend = func(pid int) {
		delete(h.prb.ids, pid)
		h.w.waitEvs = append(h.w.waitEvs, Event{PID: pid, Kind: EventFork}, Event{PID: pid, Kind: EventExit})
	}
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if got := h.outcomes()[100]; got != audit.OutcomeRaced {
		t.Fatalf("outcome %s, want raced", got)
	}
}

// ---- increment C: forced termination for escalation plans -----------------

func escalationHarness(t *testing.T, gen func(int) []*proc.Process, trees ...plan.Tree) *harness {
	h := newHarness(t, ePolicy(t, "escalation = true\n"), gen, trees...)
	h.plan.Kind, h.plan.Action, h.plan.SourcePlan = plan.KindEscalation, plan.ActionForcedStop, plan.NewID(time.Now())
	return h
}

// T062: only escalation plans send SIGKILL; the intent records KILL.
func TestEscalationSendsKillOnly(t *testing.T) {
	r := root(100)
	h := escalationHarness(t, stable(r), treeOf(r))
	h.exitOnSignal()
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 1 || h.sig.sent[0].sig != syscall.SIGKILL || h.outcomes()[100] != audit.OutcomeDone {
		t.Fatalf("sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
	lg, _ := h.l.Read()
	for _, rec := range lg.Records {
		if rec.Type == audit.TypeIntent && rec.Signal != audit.SignalKill {
			t.Fatalf("intent signal %q, want KILL", rec.Signal)
		}
	}
	// A cleanup plan never sends KILL (control).
	h = newHarness(t, ePolicy(t, ""), stable(r), treeOf(r))
	h.exitOnSignal()
	_, _ = h.apply()
	if len(h.sig.sent) != 1 || h.sig.sent[0].sig != syscall.SIGTERM {
		t.Fatalf("cleanup plan sent %v", h.sig.sent)
	}
}

// T062: re-qualification is relaxed only for activity; protection, identity
// and category rules still apply to escalation plans.
func TestEscalationRequalification(t *testing.T) {
	busy := func(int) []*proc.Process {
		p := root(100)
		v := 60.0
		p.CPUPercent = &v // handling its stop request
		return []*proc.Process{p}
	}
	h := escalationHarness(t, busy, treeOf(root(100)))
	h.exitOnSignal()
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if h.outcomes()[100] != audit.OutcomeDone {
		t.Fatalf("busy survivor: %v", h.outcomes())
	}
	protected := func(int) []*proc.Process {
		p := root(100)
		p.ServiceLabel = "com.example.job"
		return []*proc.Process{p}
	}
	h = escalationHarness(t, protected, treeOf(root(100)))
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 || h.outcomes()[100] != audit.OutcomeSkipped {
		t.Fatalf("protected survivor: sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
	h = escalationHarness(t, stable(root(100)), treeOf(root(100)))
	reused := liveOf(root(100))
	reused.StartTime = reused.StartTime.Add(time.Minute)
	h.prb.ids[100] = reused
	if _, err := h.apply(); err != nil {
		t.Fatal(err)
	}
	if len(h.sig.sent) != 0 || h.outcomes()[100] != audit.OutcomeIdentityMismatch {
		t.Fatalf("reused pid: sent=%v outcomes=%v", h.sig.sent, h.outcomes())
	}
}
