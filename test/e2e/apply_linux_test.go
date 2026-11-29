//go:build linux

package e2e

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// T052: on Linux apply is refused with the capability reason (no
// program-replacement watching), a refusal is recorded, and doctor agrees.
func TestApplyRefusedOnLinux(t *testing.T) {
	e := newEnv(t)
	sdPath := stateDir(t)
	polSrc := "version = 1\n[cleanup.category.orphans]\nmode = \"apply\"\n"
	pol := e.writePolicy(polSrc)
	pp, err := policy.Parse([]byte(polSrc))
	if err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(sdPath, false)
	if err != nil {
		t.Fatal(err)
	}
	store, err := plan.OpenStore(sd)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	p := &plan.Plan{V: 1, ID: plan.NewID(now), Kind: plan.KindCleanup, Created: now, Expires: now.Add(10 * time.Minute),
		User: audit.User{UID: os.Getuid()}, Platform: "linux", PolicyFingerprint: pp.Fingerprint(),
		Action: plan.ActionGracefulStop, Wait: plan.Duration(time.Second),
		// A pid that cannot exist: apply must refuse before looking at it.
		Trees: []plan.Tree{{Category: policy.CategoryOrphans, Root: 99999999, Members: []plan.Member{{
			Identity: plan.Identity{PID: 99999999}, Category: policy.CategoryOrphans}}}}}
	_, digest, err := store.Save(p)
	if err != nil {
		t.Fatal(err)
	}
	l := audit.New(sd)
	lg, _ := l.Read()
	exp := p.Expires
	if err := l.Append(lg, audit.Record{Type: audit.TypePlanCreated, Plan: p.ID, Digest: digest, Kind: p.Kind, Expires: &exp}); err != nil {
		t.Fatal(err)
	}
	r := e.run("apply", p.ID, "--digest", digest, "--policy", pol, "--state-dir", sdPath)
	if r.code != 5 || !strings.Contains(r.stdout, "unavailable") {
		t.Fatalf("apply on linux: %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	a := e.run("audit", "--plan", p.ID, "--state-dir", sdPath)
	if !strings.Contains(a.stdout, "plan-refused") {
		t.Fatalf("no refusal record:\n%s", a.stdout)
	}
	d := e.run("doctor", "--state-dir", sdPath, "--policy", pol)
	if !strings.Contains(d.stdout, "apply") || !strings.Contains(d.stdout, "unavailable") {
		t.Fatalf("doctor must report apply unavailable:\n%s", d.stdout)
	}
}
