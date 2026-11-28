package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/plan"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func samplePlanCreated(t *testing.T, mode string) (*plan.Created, *policy.Policy) {
	t.Helper()
	pol, err := policy.Parse([]byte("version = 1\n[cleanup.category.orphans]\nmode = \"" + mode + "\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	p := &plan.Plan{V: 1, ID: "20261129T120000Z-0123456789abcdef", Kind: plan.KindCleanup, Created: now, Expires: now.Add(15 * time.Minute),
		PolicyFingerprint: strings.Repeat("c", 64), Action: plan.ActionGracefulStop, Wait: plan.Duration(10 * time.Second),
		Trees: []plan.Tree{{Category: policy.CategoryOrphans, Root: 100, Members: []plan.Member{{
			Identity: plan.Identity{PID: 100, Exe: "~/bin/helper"}, Category: policy.CategoryOrphans, Reason: "detached idle worker"}}}}}
	res := &plan.Result{Plan: p, Samples: 3, Excluded: []plan.Candidate{{PID: 200, Name: "node", Verdict: "protected", Reason: "protected (class live-parent-mcp)"}}}
	return &plan.Created{Result: res, Plan: p, Digest: strings.Repeat("d", 64)}, pol
}

func TestPlanPreviewIncrementA(t *testing.T) {
	c, pol := samplePlanCreated(t, "apply")
	var b bytes.Buffer
	if err := WritePlanPreview(&b, c, pol, ApplyAvailability{Reason: "preview only"}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{c.Plan.ID, strings.Repeat("d", 64), "tree 100", "Excluded", "protected (class live-parent-mcp)", "apply is not available in this build"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "agent-reaper apply ") {
		t.Errorf("preview offered a runnable apply command in a build without apply:\n%s", out)
	}
}

func TestPlanApplyLine(t *testing.T) {
	c, pol := samplePlanCreated(t, "plan")
	cmd, note := applyLine(c, pol, ApplyAvailability{Available: true})
	if cmd != "" || !strings.Contains(note, "orphans (plan)") {
		t.Fatalf("plan mode: cmd=%q note=%q", cmd, note)
	}
	c, pol = samplePlanCreated(t, "apply")
	cmd, _ = applyLine(c, pol, ApplyAvailability{Available: true})
	if cmd != "agent-reaper apply "+c.Plan.ID+" --digest "+strings.Repeat("d", 64) {
		t.Fatalf("apply command = %q", cmd)
	}
}

func TestPlanResultJSON(t *testing.T) {
	c, pol := samplePlanCreated(t, "plan")
	var b bytes.Buffer
	if err := WritePlanJSON(&b, c, pol, ApplyAvailability{Reason: "preview only"}); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["schema"] != PlanResultSchema || doc["plan"].(map[string]any)["digest"] != strings.Repeat("d", 64) {
		t.Fatalf("doc = %v", doc)
	}
	for _, k := range []string{"report_only", "excluded", "runaway_candidates", "overrides"} {
		if _, ok := doc[k].([]any); !ok {
			t.Errorf("%s must be a JSON array", k)
		}
	}
	empty := &plan.Created{Result: &plan.Result{}}
	b.Reset()
	_ = WritePlanJSON(&b, empty, pol, ApplyAvailability{})
	if !strings.Contains(b.String(), `"plan": null`) {
		t.Fatalf("no plan must encode as null: %s", b.String())
	}
}

// Pass-6 finding: the human preview shows each member's key evidence.
func TestPlanPreviewShowsEvidence(t *testing.T) {
	c, pol := samplePlanCreated(t, "apply")
	c.Plan.Trees[0].Members[0].Evidence = []classify.Evidence{
		{Code: "detached", Fact: "launching parent exited; reparented to init", Effect: classify.Supports},
		{Code: "idle", Fact: "CPU 0.0% over 1s", Effect: classify.Supports},
	}
	var b bytes.Buffer
	_ = WritePlanPreview(&b, c, pol, ApplyAvailability{Reason: "x"})
	if !strings.Contains(b.String(), "evidence: launching parent exited; reparented to init; CPU 0.0% over 1s") {
		t.Fatalf("evidence missing:\n%s", b.String())
	}
	b.Reset()
	_ = WritePlanShow(&b, c.Plan, c.Digest, "pending", false)
	if !strings.Contains(b.String(), "evidence: launching parent exited") {
		t.Fatalf("plan show evidence missing:\n%s", b.String())
	}
}
