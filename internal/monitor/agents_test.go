package monitor

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

const agentSelf = 9000

func fakeProc(pid, ppid int, exe string, argv []string, rssMiB int64, cpuPct float64, env ...string) *proc.Process {
	p := proc.FakeProcess(pid, ppid, 501, exe, argv, env...)
	rss := rssMiB * 1024
	p.RSSKiB = &rss
	p.CPUPercent = &cpuPct
	return p
}

// orphanWorker is a detached Claude Code MCP subprocess: an orphan candidate
// (or, when busy, a runaway candidate) under the default rules.
func orphanWorker(pid int, rssMiB int64, cpuPct float64) *proc.Process {
	return fakeProc(pid, 1, "/opt/homebrew/bin/node",
		[]string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, rssMiB, cpuPct, "CLAUDECODE")
}

// agentSnapshot is a snapshot with this process, its shell, and ps.
func agentSnapshot(ps ...*proc.Process) *proc.Snapshot {
	me := fakeProc(agentSelf, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "status"}, 10, 0)
	shell := fakeProc(8999, 1, "/bin/zsh", []string{"zsh"}, 5, 0)
	return proc.NewFakeSnapshot(agentSelf, 501, time.Now(), append([]*proc.Process{me, shell}, ps...)...)
}

func agentPolicy() *policy.Policy {
	p := policy.Default()
	p.Cleanup.RunawayRSSMiB = 100
	p.Cleanup.RunawayCPUPercent = 50
	p.Cleanup.RunawayOpenFiles = 64
	return p
}

func entry(t *testing.T, v AgentView, pid int) AgentEntry {
	t.Helper()
	for _, e := range v.Entries {
		if e.Identity.PID == pid {
			return e
		}
	}
	t.Fatalf("pid %d not in entries: %+v", pid, v.Entries)
	return AgentEntry{}
}

func hasFlag(e AgentEntry, f string) bool {
	for _, x := range e.Flags {
		if x == f {
			return true
		}
	}
	return false
}

func noFiles(context.Context, []int) map[int]int { return map[int]int{} }

// FR-012: per-harness process, session and RSS totals.
func TestAgentViewHarnessTotals(t *testing.T) {
	sess := fakeProc(200, 8999, "/Users/u/.local/bin/claude", []string{"claude"}, 300, 1)
	sess.HasTTY = true
	child := fakeProc(201, 200, "/opt/homebrew/bin/node", []string{"node", "tool.js"}, 50, 0)
	sess2 := fakeProc(210, 8999, "/Users/u/.local/bin/claude", []string{"claude"}, 200, 0)
	sess2.HasTTY = true
	codex := fakeProc(300, 8999, "/opt/homebrew/bin/codex", []string{"codex"}, 120, 0)
	codex.HasTTY = true
	v := BuildAgentView(context.Background(), agentSnapshot(sess, child, sess2, codex), agentPolicy(), noFiles)
	if v.Avail != Avail {
		t.Fatalf("availability %s (%s)", v.Avail, v.Reason)
	}
	got := map[string]HarnessTotal{}
	for _, h := range v.Harnesses {
		got[h.Harness] = h
	}
	cc := got["claude-code"]
	if cc.Sessions != 2 || cc.Processes < 3 {
		t.Errorf("claude-code totals: %+v", cc)
	}
	if !cc.RSS.OK() || cc.RSS.Num < float64((300+50+200)<<20) {
		t.Errorf("claude-code rss: %+v", cc.RSS)
	}
	if cx := got["codex"]; cx.Processes != 1 || cx.Sessions != 1 || cx.RSS.Num != float64(120<<20) {
		t.Errorf("codex totals: %+v", cx)
	}
	if _, ok := got["none"]; ok {
		t.Error("unrecognized processes counted as a harness")
	}
}

// FR-013: top lists by RSS, CPU and open files, sized by monitor.top.
func TestAgentViewTopLists(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.Top = 2
	a := orphanWorker(101, 10, 0)
	b := orphanWorker(102, 30, 20)
	c := orphanWorker(103, 20, 40)
	files := func(_ context.Context, pids []int) map[int]int {
		out := map[int]int{}
		for _, p := range pids {
			out[p] = map[int]int{101: 9, 102: 3, 103: 5}[p]
		}
		return out
	}
	v := BuildAgentView(context.Background(), agentSnapshot(a, b, c), pol, files)
	keys := func(pids ...int) []string {
		var out []string
		for _, p := range pids {
			out = append(out, entry(t, v, p).Identity.Key())
		}
		return out
	}
	eq := func(name string, got, want []string) {
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	eq("top_rss", v.TopRSS, keys(102, 103))
	eq("top_cpu", v.TopCPU, keys(103, 102))
	eq("top_files", v.TopFiles, keys(101, 103))
	if e := entry(t, v, 102); !e.CPUCores.OK() || e.CPUCores.Num != 0.2 {
		t.Errorf("cpu_cores = %+v, want 0.2", e.CPUCores)
	}
}

// FR-014: open files are counted for at most fd_cap processes, largest RSS
// first; the rest are "not measured", and unreadable counts are unavailable,
// never 0.
func TestAgentViewFDCap(t *testing.T) {
	pol := agentPolicy()
	pol.Monitor.FDCap = 2
	pol.Monitor.Top = 10
	big := orphanWorker(101, 90, 0)
	mid := orphanWorker(102, 80, 0)
	small := orphanWorker(103, 5, 0)
	var asked []int
	files := func(_ context.Context, pids []int) map[int]int {
		asked = append(asked, pids...)
		return map[int]int{101: 7} // 102 unreadable
	}
	v := BuildAgentView(context.Background(), agentSnapshot(big, mid, small), pol, files)
	if len(asked) != 2 || asked[0] != 101 || asked[1] != 102 {
		t.Errorf("measured %v, want [101 102] (largest RSS first, at most fd_cap)", asked)
	}
	if v.FilesMeasured != 1 {
		t.Errorf("files_measured = %d, want 1", v.FilesMeasured)
	}
	if e := entry(t, v, 101); !e.OpenFiles.OK() || e.OpenFiles.Num != 7 {
		t.Errorf("101 open_files = %+v", e.OpenFiles)
	}
	if e := entry(t, v, 102); e.OpenFiles.Avail != Unavailable || e.OpenFiles.Reason == "not measured" {
		t.Errorf("102 open_files = %+v, want unavailable (unreadable)", e.OpenFiles)
	}
	if e := entry(t, v, 103); e.OpenFiles.Avail != Unavailable || e.OpenFiles.Reason != "not measured" {
		t.Errorf("103 open_files = %+v, want not measured", e.OpenFiles)
	}

	pol.Monitor.FDCap = 0
	asked = nil
	v = BuildAgentView(context.Background(), agentSnapshot(big), pol, files)
	if len(asked) != 0 || v.FilesMeasured != 0 {
		t.Errorf("fd_cap 0 measured %v", asked)
	}
}

// FR-015: rss and open_files flags at (not only over) the cleanup.runaway
// thresholds; CPU at the threshold is high_cpu until persistence is shown.
func TestAgentViewFlags(t *testing.T) {
	pol := agentPolicy()
	atRSS := orphanWorker(101, 100, 0) // exactly the threshold
	below := orphanWorker(102, 99, 0)
	hot := orphanWorker(103, 10, 50)
	fds := orphanWorker(104, 10, 0)
	files := func(context.Context, []int) map[int]int { return map[int]int{104: 64, 101: 1, 102: 1, 103: 1} }
	v := BuildAgentView(context.Background(), agentSnapshot(atRSS, below, hot, fds), pol, files)
	if e := entry(t, v, 101); !hasFlag(e, FlagRSS) || len(e.Exceeded) == 0 {
		t.Errorf("101 at the RSS threshold: flags %v exceeded %v", e.Flags, e.Exceeded)
	}
	if e := entry(t, v, 102); len(e.Flags) != 0 {
		t.Errorf("102 below every threshold flagged %v", e.Flags)
	}
	if e := entry(t, v, 103); !hasFlag(e, FlagHighCPU) || hasFlag(e, FlagPersistentHighCPU) {
		t.Errorf("103 flags %v, want high_cpu only", e.Flags)
	}
	if e := entry(t, v, 104); !hasFlag(e, FlagOpenFiles) {
		t.Errorf("104 flags %v, want open_files", e.Flags)
	}
}

// FR-016: suggestions per candidacy.
func TestAgentViewSuggestions(t *testing.T) {
	pol := agentPolicy()
	runaway := orphanWorker(101, 500, 80) // busy, detached, owned: runaway candidate
	// Protected: an MCP server under a live session.
	sess := fakeProc(200, 8999, "/Users/u/.local/bin/claude", []string{"claude"}, 10, 0)
	sess.HasTTY = true
	mcp := fakeProc(201, 200, "/opt/homebrew/bin/node",
		[]string{"npm exec @modelcontextprotocol/server-memory"}, 500, 0)
	// Not a candidate: a worker with a terminal.
	tty := orphanWorker(102, 500, 0)
	tty.HasTTY = true
	v := BuildAgentView(context.Background(), agentSnapshot(runaway, sess, mcp, tty), pol, noFiles)

	r := entry(t, v, 101)
	if r.Candidate != CandidateRunaway || r.Suggestion != "agent-reaper plan --runaway 101" {
		t.Errorf("runaway candidate: %+v", r)
	}
	if r.ModePermits == nil || *r.ModePermits {
		t.Errorf("default runaways mode is report: mode_permits must be false, got %v", r.ModePermits)
	}
	if !strings.Contains(r.CandidateReason, "re-checks") {
		t.Errorf("candidate reason lacks the re-check note: %q", r.CandidateReason)
	}

	p := entry(t, v, 201)
	if p.Candidate != CandidateProtected || p.Protected == "" || strings.Contains(p.Suggestion, "agent-reaper plan") ||
		!strings.Contains(p.Suggestion, "own controls") {
		t.Errorf("protected: %+v", p)
	}

	n := entry(t, v, 102)
	if n.Candidate != CandidateNone || n.Suggestion != "" || n.CandidateReason == "" {
		t.Errorf("not a candidate: %+v", n)
	}

	pol.Cleanup.Categories[policy.CategoryRunaways] = policy.CategoryPolicy{Mode: policy.ModePlan}
	v = BuildAgentView(context.Background(), agentSnapshot(orphanWorker(101, 500, 80)), pol, noFiles)
	if e := entry(t, v, 101); e.ModePermits == nil || !*e.ModePermits {
		t.Errorf("runaways in plan mode: mode_permits %v", e.ModePermits)
	}
}

// The view never carries argv, environment or a raw executable path; names
// are redacted.
func TestAgentViewNoArgvOrSecrets(t *testing.T) {
	secret := "ghp_" + strings.Repeat("A1b2", 9)
	p := orphanWorker(101, 500, 0)
	p.Executable = "/tmp/" + secret + "/node"
	p.Argv = []string{"node", "--token=" + secret}
	p.IdentityArgv = proc.Sensitive(p.Argv)
	v := BuildAgentView(context.Background(), agentSnapshot(p), agentPolicy(), noFiles)
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) || strings.Contains(string(b), "--token") {
		t.Errorf("view leaks argv or secret: %s", b)
	}
	r, _ := json.Marshal(v.Recorded())
	for _, f := range []string{`"name"`, `"role"`, `"flags"`, `"candidate"`, `"suggestion"`, `"mode_permits"`} {
		if strings.Contains(string(r), f) {
			t.Errorf("recorded projection carries display-only field %s: %s", f, r)
		}
	}
	for _, f := range []string{`"identity"`, `"harness"`, `"rss"`, `"cpu_cores"`, `"open_files"`} {
		if !strings.Contains(string(r), f) {
			t.Errorf("recorded projection lacks %s: %s", f, r)
		}
	}
}

// A failed process collection makes the view unavailable, never empty.
func TestAgentCollectorFailure(t *testing.T) {
	ac := &AgentCollector{Procs: proc.FakeCollector{Err: os.ErrPermission}, Policy: agentPolicy(), OpenFiles: noFiles}
	v := ac.Collect(context.Background())
	if v.Avail != Unavailable || v.Reason == "" {
		t.Errorf("view %+v, want unavailable with a reason", v)
	}
}

// FR-016: flagging writes nothing — no plan file, no ledger record. Status
// with the agent view leaves the state directory unchanged.
func TestAgentViewWritesNothing(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	before := listTree(t, dir)
	pol := agentPolicy()
	pol.Cleanup.Categories[policy.CategoryRunaways] = policy.CategoryPolicy{Mode: policy.ModeApply}
	c := collector(darwinFake())
	c.Agents = &AgentCollector{Procs: proc.FakeCollector{Snap: agentSnapshot(orphanWorker(101, 500, 80))},
		Policy: pol, OpenFiles: noFiles}
	v := Status(context.Background(), pol, c, dir)
	if v.Sample.Agents == nil || v.Sample.Agents.Avail != Avail {
		t.Fatalf("agent view missing: %+v", v.Sample.Agents)
	}
	if after := listTree(t, dir); after != before {
		t.Errorf("state directory changed:\nbefore %s\nafter  %s", before, after)
	}
}

func listTree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		out = append(out, strings.TrimPrefix(p, dir)+":"+info.Mode().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, ",")
}
