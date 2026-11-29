package execute

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

var authNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type authFixture struct {
	sd     *state.Dir
	l      *audit.Ledger
	lg     *audit.Log
	store  *plan.Store
	pol    *policy.Policy
	p      *plan.Plan
	digest string
}

func applyPolicy(t *testing.T, mode string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte("version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[cleanup]\napply_window = \"1s\"\napply_samples = 2\nwait = \"2s\"\n[cleanup.category.orphans]\nmode = \"" + mode + "\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func newAuthFixture(t *testing.T) *authFixture {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(d, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := plan.OpenStore(sd)
	if err != nil {
		t.Fatal(err)
	}
	pol := applyPolicy(t, "apply")
	p := &plan.Plan{V: 1, ID: plan.NewID(authNow.Add(-time.Minute)), Kind: plan.KindCleanup, Created: authNow.Add(-time.Minute),
		Expires: authNow.Add(14 * time.Minute), User: audit.User{UID: 501}, Platform: "darwin",
		PolicyFingerprint: pol.Fingerprint(), Action: plan.ActionGracefulStop, Wait: plan.Duration(2 * time.Second),
		Trees: []plan.Tree{{Category: policy.CategoryOrphans, Root: 100, Members: []plan.Member{{
			Identity: plan.Identity{PID: 100}, Category: policy.CategoryOrphans}}}}}
	_, digest, err := store.Save(p)
	if err != nil {
		t.Fatal(err)
	}
	l := audit.New(sd)
	l.Now = func() time.Time { return authNow }
	lg, _ := l.Read()
	exp := p.Expires
	if err := l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: p.ID, Digest: digest, Kind: p.Kind, Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	return &authFixture{sd: sd, l: l, lg: lg, store: store, pol: pol, p: p, digest: digest}
}

func (f *authFixture) env() Env { return Env{Now: authNow, UID: 501, Policy: f.pol} }

func TestAuthorizeAccepts(t *testing.T) {
	f := newAuthFixture(t)
	a, reason := Authorize(f.lg, f.store, Request{PlanID: f.p.ID, Digest: f.digest}, f.env())
	if reason != "" || a == nil || a.Plan.ID != f.p.ID || a.Digest != f.digest {
		t.Fatalf("a=%v reason=%q", a, reason)
	}
}

// H24, FR-020/FR-021: every refusal condition refuses the whole plan.
func TestAuthorizeRefusals(t *testing.T) {
	cases := map[string]struct {
		mut  func(f *authFixture, req *Request, env *Env)
		want string
	}{
		"invalid id":     {func(f *authFixture, r *Request, e *Env) { r.PlanID = "../../x" }, "invalid plan id"},
		"unknown id":     {func(f *authFixture, r *Request, e *Env) { r.PlanID = plan.NewID(authNow) }, "no creation record"},
		"missing digest": {func(f *authFixture, r *Request, e *Env) { r.Digest = "" }, "digest is required"},
		"wrong digest":   {func(f *authFixture, r *Request, e *Env) { r.Digest = strings.Repeat("0", 64) }, "does not match"},
		"prefix digest":  {func(f *authFixture, r *Request, e *Env) { r.Digest = f.digest[:12] }, "does not match"},
		"upper digest":   {func(f *authFixture, r *Request, e *Env) { r.Digest = strings.ToUpper(f.digest) }, "does not match"},
		"before created": {func(f *authFixture, r *Request, e *Env) { e.Now = authNow.Add(-2 * time.Minute) }, "before the plan"},
		"expired":        {func(f *authFixture, r *Request, e *Env) { e.Now = authNow.Add(time.Hour) }, "expired"},
		"other user":     {func(f *authFixture, r *Request, e *Env) { e.UID = 502 }, "different user"},
		"policy changed": {func(f *authFixture, r *Request, e *Env) {
			e.Policy = applyPolicy(t, "apply")
			e.Policy.Cleanup.Wait = 3 * time.Second
		}, "policy changed"},
		"mode plan": {func(f *authFixture, r *Request, e *Env) {
			e.Policy = applyPolicy(t, "plan")
			f.forceFingerprint(t, e.Policy)
			r.PlanID, r.Digest = f.p.ID, f.digest
		}, "orphans is in plan mode"},
		"no watcher": {func(f *authFixture, r *Request, e *Env) { e.WatchErr = ErrUnsupported }, "unavailable"},
		"altered file": {func(f *authFixture, r *Request, e *Env) {
			path := filepath.Join(f.store.Dir, f.p.ID+".json")
			b, _ := os.ReadFile(path)
			_ = os.WriteFile(path, []byte(strings.Replace(string(b), `"wait":"2s"`, `"wait":"9s"`, 1)), 0o600)
		}, "differs from its recorded digest"},
		"0644 file": {func(f *authFixture, r *Request, e *Env) {
			_ = os.Chmod(filepath.Join(f.store.Dir, f.p.ID+".json"), 0o644)
		}, "plan file unusable"},
		"applied": {func(f *authFixture, r *Request, e *Env) {
			_ = f.l.Append(f.lg, audit.Record{Type: audit.TypeApplyStarted, Plan: f.p.ID})
			_ = f.l.Append(f.lg, audit.Record{Type: audit.TypeApplyEnded, Plan: f.p.ID})
		}, "already applied"},
		"interrupted": {func(f *authFixture, r *Request, e *Env) {
			_ = f.l.Append(f.lg, audit.Record{Type: audit.TypeApplyStarted, Plan: f.p.ID})
		}, "interrupted"},
	}
	for name, c := range cases {
		f := newAuthFixture(t)
		req, env := Request{PlanID: f.p.ID, Digest: f.digest}, f.env()
		c.mut(f, &req, &env)
		a, reason := Authorize(f.lg, f.store, req, env)
		if a != nil || !strings.Contains(reason, c.want) {
			t.Errorf("%s: a=%v reason=%q, want containing %q", name, a != nil, reason, c.want)
		}
	}
}

// forceFingerprint rewrites the plan and its record so the plan matches pol's
// fingerprint (used to reach the category-mode check).
func (f *authFixture) forceFingerprint(t *testing.T, pol *policy.Policy) {
	t.Helper()
	p := *f.p
	p.ID = plan.NewID(authNow.Add(-time.Minute))
	p.PolicyFingerprint = pol.Fingerprint()
	_, digest, err := f.store.Save(&p)
	if err != nil {
		t.Fatal(err)
	}
	exp := p.Expires
	if err := f.l.Append(f.lg, audit.Record{Type: audit.TypePlanCreated, Plan: p.ID, Digest: digest, Kind: p.Kind, Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	f.p, f.digest = &p, digest
}

// escalationOf saves an escalation plan for f.p and returns it with its digest.
func escalationOf(t *testing.T, f *authFixture) (*plan.Plan, string) {
	t.Helper()
	p := *f.p
	p.ID, p.Kind, p.Action, p.SourcePlan = plan.NewID(authNow.Add(-time.Minute)), plan.KindEscalation, plan.ActionForcedStop, f.p.ID
	_, digest, err := f.store.Save(&p)
	if err != nil {
		t.Fatal(err)
	}
	exp := p.Expires
	if err := f.l.Append(f.lg, audit.Record{Type: audit.TypeEscalationCreated, Plan: p.ID, Digest: digest, Kind: p.Kind, Expires: &exp, SourcePlan: f.p.ID}); err != nil {
		t.Fatal(err)
	}
	return &p, digest
}

func escPolicyFor(t *testing.T, escalation string) *policy.Policy {
	t.Helper()
	p, err := policy.Parse([]byte("version = 1\n[sampling]\nidle_cpu_percent = 5.0\n[cleanup]\napply_window = \"1s\"\napply_samples = 2\nwait = \"2s\"\n[cleanup.category.orphans]\nmode = \"apply\"\nescalation = " + escalation + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// FR-033/FR-034: an escalation plan is authorized only when its source plan
// completed an apply and every category permits escalation.
func TestAuthorizeEscalation(t *testing.T) {
	// Source still pending (no completed apply): refused.
	f := newAuthFixture(t)
	f.pol = escPolicyFor(t, "true")
	f.forceFingerprint(t, f.pol)
	e, digest := escalationOf(t, f)
	if a, reason := Authorize(f.lg, f.store, Request{PlanID: e.ID, Digest: digest}, f.env()); a != nil || !strings.Contains(reason, "no completed apply") {
		t.Fatalf("pending source: a=%v reason=%q", a != nil, reason)
	}
	// Source applied: authorized.
	_ = f.l.Append(f.lg, audit.Record{Type: audit.TypeApplyStarted, Plan: f.p.ID})
	_ = f.l.Append(f.lg, audit.Record{Type: audit.TypeApplyEnded, Plan: f.p.ID})
	if a, reason := Authorize(f.lg, f.store, Request{PlanID: e.ID, Digest: digest}, f.env()); a == nil || reason != "" {
		t.Fatalf("applied source: reason=%q", reason)
	}
	// Escalation not permitted for the category: refused.
	g := newAuthFixture(t)
	g.pol = escPolicyFor(t, "false")
	g.forceFingerprint(t, g.pol)
	_ = g.l.Append(g.lg, audit.Record{Type: audit.TypeApplyStarted, Plan: g.p.ID})
	_ = g.l.Append(g.lg, audit.Record{Type: audit.TypeApplyEnded, Plan: g.p.ID})
	e2, d2 := escalationOf(t, g)
	if a, reason := Authorize(g.lg, g.store, Request{PlanID: e2.ID, Digest: d2}, g.env()); a != nil || !strings.Contains(reason, "not permitted") {
		t.Fatalf("not permitted: a=%v reason=%q", a != nil, reason)
	}
	// A cleanup plan can never carry a forced action.
	h := newAuthFixture(t)
	p := *h.p
	p.ID, p.Action = plan.NewID(authNow.Add(-time.Minute)), plan.ActionForcedStop
	_, d3, _ := h.store.Save(&p)
	exp := p.Expires
	_ = h.l.Append(h.lg, audit.Record{Type: audit.TypePlanCreated, Plan: p.ID, Digest: d3, Kind: p.Kind, Expires: &exp})
	if a, reason := Authorize(h.lg, h.store, Request{PlanID: p.ID, Digest: d3}, h.env()); a != nil || !strings.Contains(reason, "graceful") {
		t.Fatalf("forced cleanup: a=%v reason=%q", a != nil, reason)
	}
}
