//go:build darwin

package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// mustBeFixtureOnlyPlan is the plan-content guard every e2e apply goes
// through (T045): the test fails before apply unless the state directory is
// inside this test's temporary area and every plan member is one of the
// fixture processes the test started.
func mustBeFixtureOnlyPlan(t *testing.T, stateDir, planID string, fixtures map[int]bool) {
	t.Helper()
	tmpRoot := filepath.Dir(t.TempDir())
	if !strings.HasPrefix(stateDir, tmpRoot+string(filepath.Separator)) {
		t.Fatalf("guard: state dir %s is outside the test's temporary area %s", stateDir, tmpRoot)
	}
	b, err := os.ReadFile(filepath.Join(stateDir, "plans", planID+".json"))
	if err != nil {
		t.Fatalf("guard: %v", err)
	}
	var p struct {
		Trees []struct {
			Members []struct {
				Identity struct {
					PID int `json:"pid"`
				} `json:"identity"`
			} `json:"members"`
		} `json:"trees"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatalf("guard: %v", err)
	}
	n := 0
	for _, tr := range p.Trees {
		for _, m := range tr.Members {
			n++
			if !fixtures[m.Identity.PID] {
				t.Fatalf("guard: plan member %d is not a fixture started by this test; refusing to apply", m.Identity.PID)
			}
		}
	}
	if n == 0 {
		t.Fatal("guard: plan has no members")
	}
}

// fixtureTree returns the pids of f and every descendant started after it
// (all task-owned).
func fixtureTree(t *testing.T, fs ...*testfixture.Fixture) map[int]bool {
	t.Helper()
	s, err := proc.NewCollector().Collect(context.Background(), proc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]bool{}
	for _, f := range fs {
		out[f.PID] = true
		for _, d := range s.Descendants(f.PID) {
			if !d.StartTime.Before(f.Start) {
				out[d.PID] = true
			}
		}
	}
	return out
}
