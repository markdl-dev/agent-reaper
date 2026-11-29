package classify

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

func classifyWith(t *testing.T, opt Options, ps ...*proc.Process) *Result {
	t.Helper()
	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "plan"})
	shell := fp(8999, 1, "/bin/zsh", []string{"zsh"})
	return ClassifyWith(proc.NewFakeSnapshot(self, 501, time.Now(), append([]*proc.Process{me, shell}, ps...)...), nil, opt)
}

// A busy detached worker is a candidate only when activity is ignored
// (runaway pre-candidate, spec FR-013); default classification is unchanged.
func TestIgnoreActivityOnlyRelaxesBusy(t *testing.T) {
	hot := busy(orphanMCP(100, "CLAUDECODE"))
	want(t, classifyWith(t, Options{}, hot), 100, taxonomy.VerdictInUse)
	it := want(t, classifyWith(t, Options{IgnoreActivity: true}, busy(orphanMCP(100, "CLAUDECODE"))), 100, taxonomy.VerdictOrphanCandidate)
	found := false
	for _, e := range it.Evidence {
		if e.Code == "activity-ignored" {
			found = true
		}
		if e.Code == "idle" {
			t.Errorf("busy process must not claim idle evidence: %+v", e)
		}
	}
	if !found {
		t.Errorf("missing activity-ignored evidence: %+v", it.Evidence)
	}
}

func TestIgnoreActivityKeepsOtherBlockers(t *testing.T) {
	opt := Options{IgnoreActivity: true}
	tty := busy(orphanMCP(100, "CLAUDECODE"))
	tty.HasTTY = true
	want(t, classifyWith(t, opt, tty), 100, taxonomy.VerdictInUse)

	young := busy(orphanMCP(101, "CLAUDECODE"))
	young.StartTime = time.Now()
	want(t, classifyWith(t, opt, young), 101, taxonomy.VerdictInUse)

	unreadable := busy(orphanMCP(102, "CLAUDECODE"))
	unreadable.DetailsReadable, unreadable.ReadError = false, "denied"
	if v := classifyWith(t, opt, unreadable).Items[102].Verdict; v == taxonomy.VerdictOrphanCandidate {
		t.Error("unreadable process became a candidate")
	}

	unknown := orphanMCP(103, "CLAUDECODE")
	unknown.CPUPercent = nil
	want(t, classifyWith(t, opt, unknown), 103, taxonomy.VerdictUnknown)

	other := busy(orphanMCP(104, "CLAUDECODE"))
	other.UID = 502
	want(t, classifyWith(t, opt, other), 104, taxonomy.VerdictProtected)

	sess := fp(200, 8999, "~/.local/bin/claude", []string{"claude"})
	mcp := busy(fp(201, 200, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"}))
	want(t, classifyWith(t, opt, sess, mcp), 201, taxonomy.VerdictProtected)

	svc := busy(orphanMCP(105, "CLAUDECODE"))
	svc.ServiceLabel = "com.example.job"
	want(t, classifyWith(t, opt, svc), 105, taxonomy.VerdictProtected)
}

// Descendants of a runaway root may be busy, but every other member blocker
// still applies.
func TestIgnoreActivityTreeMembers(t *testing.T) {
	opt := Options{IgnoreActivity: true}
	root := busy(orphanMCP(100, "CLAUDECODE"))
	child := busy(fp(101, 100, "/usr/bin/esbuild", []string{"esbuild", "--service"}))
	r := classifyWith(t, opt, root, child)
	want(t, r, 100, taxonomy.VerdictOrphanCandidate)
	want(t, r, 101, taxonomy.VerdictOrphanCandidate)

	root2 := busy(orphanMCP(110, "CLAUDECODE"))
	child2 := busy(fp(111, 110, "/usr/bin/esbuild", []string{"esbuild"}))
	child2.HasTTY = true
	r = classifyWith(t, opt, root2, child2)
	if v := r.Items[110].Verdict; v == taxonomy.VerdictOrphanCandidate {
		t.Errorf("root with a tty descendant became a candidate (%s)", r.Items[110].Reason)
	}
	// Without the option a busy child blocks the tree as before.
	r = classifyWith(t, Options{}, orphanMCP(120, "CLAUDECODE"), busy(fp(121, 120, "/usr/bin/esbuild", []string{"esbuild"})))
	want(t, r, 120, taxonomy.VerdictInUse)
}

// Pass-2 finding: a busy runaway root admitted by IgnoreActivity must not be
// described as idle.
func TestIgnoreActivityReasonNotIdle(t *testing.T) {
	it := want(t, classifyWith(t, Options{IgnoreActivity: true}, busy(orphanMCP(100, "CLAUDECODE"))), 100, taxonomy.VerdictOrphanCandidate)
	if strings.Contains(it.Reason, "idle") || !strings.Contains(it.Reason, "activity not considered") {
		t.Fatalf("reason = %q", it.Reason)
	}
	idle := want(t, classifyWith(t, Options{IgnoreActivity: true}, orphanMCP(101, "CLAUDECODE")), 101, taxonomy.VerdictOrphanCandidate)
	if !strings.Contains(idle.Reason, "idle") {
		t.Fatalf("idle reason = %q", idle.Reason)
	}
}
