package classify

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

const self = 9000

func busy(p *proc.Process) *proc.Process {
	v := 50.0
	p.CPUPercent = &v
	return p
}

func classify(t *testing.T, pol *policy.Policy, ps ...*proc.Process) *Result {
	t.Helper()
	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "scan"})
	shell := fp(8999, 1, "/bin/zsh", []string{"zsh"})
	all := append([]*proc.Process{me, shell}, ps...)
	return Classify(proc.NewFakeSnapshot(self, 501, time.Now(), all...), pol)
}

func want(t *testing.T, r *Result, pid int, verdict string) *Item {
	t.Helper()
	it := r.Items[pid]
	if it == nil {
		t.Fatalf("pid %d missing", pid)
	}
	if it.Verdict != verdict {
		t.Errorf("pid %d (%s): verdict %s (%s), want %s; evidence=%+v missing=%+v", pid, it.Process.Executable, it.Verdict, it.Reason, verdict, it.Evidence, it.Missing)
	}
	if it.Verdict != taxonomy.VerdictNotAgent && it.Reason == "" {
		t.Errorf("pid %d: empty reason", pid)
	}
	return it
}

func orphanMCP(pid int, env ...string) *proc.Process {
	// Real argv (not a rewritten title): the interpreter runs an MCP package script.
	return fp(pid, 1, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, env...)
}

func TestGenuineOrphanCandidate(t *testing.T) {
	r := classify(t, nil, orphanMCP(100, "CLAUDECODE"))
	it := want(t, r, 100, taxonomy.VerdictOrphanCandidate)
	codes := map[string]bool{}
	for _, e := range it.Evidence {
		codes[e.Code] = true
	}
	for _, c := range []string{"detached", "details", "not-service", "idle", "past-grace", "no-tty", "owned", "worker-role", "no-protection"} {
		if !codes[c] {
			t.Errorf("missing supporting evidence %q: %+v", c, it.Evidence)
		}
	}
}

// H03: age, no TTY, memory must not make a live-parent MCP server an orphan.
func TestLiveParentMCPProtected(t *testing.T) {
	sess := fp(200, 8999, "~/.local/bin/claude", []string{"claude"})
	mcp := fp(201, 200, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"})
	r := classify(t, nil, sess, mcp)
	it := want(t, r, 201, taxonomy.VerdictProtected)
	if it.Protection.Class != taxonomy.ClassLiveParentMCP {
		t.Errorf("class %s", it.Protection.Class)
	}
}

// H05: text in argv never makes a process an agent.
func TestDecoyTextNotAgent(t *testing.T) {
	d := fp(300, 1, "/usr/bin/python3", []string{"python3", "w.py", "claude", "mcp", "stream-json", "--session-id", "x"})
	r := classify(t, nil, d)
	want(t, r, 300, taxonomy.VerdictNotAgent)
}

func TestServiceManagedProtected(t *testing.T) {
	p := orphanMCP(400, "CLAUDECODE")
	p.ServiceLabel = "com.example.mcp"
	r := classify(t, nil, p)
	if it := want(t, r, 400, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassService {
		t.Errorf("class %s", it.Protection.Class)
	}
}

func TestLaunchedUnderIsNotMembership(t *testing.T) {
	p := orphanMCP(401, "CLAUDECODE")
	p.LaunchedUnder = "application.com.googlecode.iterm2.1"
	r := classify(t, nil, p)
	want(t, r, 401, taxonomy.VerdictOrphanCandidate)
}

func TestMultiplexerAndRuntimeAndGateway(t *testing.T) {
	tm := fp(500, 1, "/opt/homebrew/bin/tmux", []string{"tmux"})
	col := fp(501, 1, "/opt/homebrew/bin/colima", []string{"colima"})
	gw := fp(502, 1, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/openclaw/dist/index.js", "gateway"})
	gwChild := fp(503, 502, "/opt/homebrew/bin/node", []string{"npm exec some-mcp-server"})
	gwGrand := fp(504, 503, "/bin/sh", []string{"sh"})
	r := classify(t, nil, tm, col, gw, gwChild, gwGrand)
	want(t, r, 500, taxonomy.VerdictProtected)
	want(t, r, 501, taxonomy.VerdictProtected)
	want(t, r, 502, taxonomy.VerdictProtected)
	want(t, r, 503, taxonomy.VerdictProtected)
	if it := want(t, r, 504, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassGateway && it.Protection.Class != taxonomy.ClassLiveSessionChild {
		t.Errorf("grandchild protection class %s", it.Protection.Class)
	}
}

func TestSupervisedChild(t *testing.T) {
	gw := fp(600, 1, "/usr/bin/python3", []string{"python3", "-I", "-c", "x"})
	gw.ServiceLabel = "ai.hermes.gateway"
	daemon := fp(601, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	r := classify(t, nil, gw, daemon)
	if it := want(t, r, 601, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassHarnessSupervised {
		t.Errorf("class %s", it.Protection.Class)
	}
	// Without a running supervisor the same daemon may become a candidate.
	r2 := classify(t, nil, fp(602, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN"))
	want(t, r2, 602, taxonomy.VerdictOrphanCandidate)
}

// H04: detached agent sessions (e.g. stream-json runs) are never candidates.
func TestDetachedSessionUnknown(t *testing.T) {
	s := fp(700, 1, "~/.local/bin/claude", []string{"claude", "-p", "--output-format", "stream-json"})
	r := classify(t, nil, s)
	want(t, r, 700, taxonomy.VerdictUnknown)
}

func TestYoungBusyTTYZombie(t *testing.T) {
	young := orphanMCP(800, "CLAUDECODE")
	young.StartTime = time.Now().Add(-time.Minute)
	hot := busy(orphanMCP(801, "CLAUDECODE"))
	tty := orphanMCP(802, "CLAUDECODE")
	tty.HasTTY = true
	z := orphanMCP(803, "CLAUDECODE")
	z.State = proc.StateZombie
	r := classify(t, nil, young, hot, tty, z)
	want(t, r, 800, taxonomy.VerdictInUse)
	want(t, r, 801, taxonomy.VerdictInUse)
	want(t, r, 802, taxonomy.VerdictInUse)
	want(t, r, 803, taxonomy.VerdictUnknown)
}

func TestMissingEvidenceUnknown(t *testing.T) {
	noCPU := orphanMCP(900, "CLAUDECODE")
	noCPU.CPUPercent = nil
	unreadable := orphanMCP(901, "CLAUDECODE")
	unreadable.DetailsReadable = false
	unreadable.ReadError = "permission denied"
	r := classify(t, nil, noCPU, unreadable)
	if it := want(t, r, 900, taxonomy.VerdictUnknown); len(it.Missing) == 0 {
		t.Error("missing evidence not listed")
	}
	want(t, r, 901, taxonomy.VerdictUnknown)

	s := proc.NewFakeSnapshot(self, 501, time.Now(), orphanMCP(902, "CLAUDECODE"))
	s.ServiceMapAvailable = false
	s.ServiceMapError = "launchctl failed"
	if it := Classify(s, nil).Items[902]; it.Verdict != taxonomy.VerdictUnknown {
		t.Errorf("no service map: %s", it.Verdict)
	}
}

func TestOtherUserAndSelf(t *testing.T) {
	o := orphanMCP(1000, "CLAUDECODE")
	o.UID = 0
	o.DetailsReadable = false
	r := classify(t, nil, o)
	if it := want(t, r, 1000, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassOtherUser {
		t.Error("other-user class")
	}
	// self with agent marker is protected as self
	me := fp(self, 1, "/usr/local/bin/agent-reaper", []string{"agent-reaper"}, "CLAUDECODE")
	s := proc.NewFakeSnapshot(self, 501, time.Now(), me)
	if it := Classify(s, nil).Items[self]; it.Verdict != taxonomy.VerdictProtected || it.Protection.Class != taxonomy.ClassSelf {
		t.Errorf("self: %s", it.Verdict)
	}
}

func TestOrphanTree(t *testing.T) {
	root := orphanMCP(1100, "CLAUDECODE")
	child := fp(1101, 1100, "/opt/homebrew/bin/node", []string{"node", "worker.js"})
	r := classify(t, nil, root, child)
	want(t, r, 1100, taxonomy.VerdictOrphanCandidate)
	if it := want(t, r, 1101, taxonomy.VerdictOrphanCandidate); it.TreeRoot != 1100 {
		t.Errorf("tree root %d", it.TreeRoot)
	}
	// A busy descendant blocks the whole tree.
	root2 := orphanMCP(1200, "CLAUDECODE")
	child2 := busy(fp(1201, 1200, "/opt/homebrew/bin/node", []string{"node", "worker.js"}))
	r2 := classify(t, nil, root2, child2)
	want(t, r2, 1200, taxonomy.VerdictInUse)
	if r2.Items[1201].Verdict == taxonomy.VerdictOrphanCandidate {
		t.Error("busy child must not be a candidate")
	}
	// A protected descendant blocks too.
	root3 := orphanMCP(1300, "CLAUDECODE")
	tmuxChild := fp(1301, 1300, "/opt/homebrew/bin/tmux", []string{"tmux"})
	r3 := classify(t, nil, root3, tmuxChild)
	want(t, r3, 1300, taxonomy.VerdictUnknown)
	want(t, r3, 1301, taxonomy.VerdictProtected)
}

func TestOperatorRulesAndOverrides(t *testing.T) {
	pol, err := policy.Parse([]byte(`version = 1
[[protect]]
name = "keep-memory"
role = "mcp-server"
harness = "claude-code"
reason = "shared memory server"
[[override]]
name = "lab"
unprotect_class = "multiplexer"
reason = "lab"
`))
	if err != nil {
		t.Fatal(err)
	}
	r := classify(t, pol, orphanMCP(1400, "CLAUDECODE"), fp(1401, 1, "/opt/homebrew/bin/tmux", []string{"tmux"}))
	it := want(t, r, 1400, taxonomy.VerdictProtected)
	if it.Protection.Class != taxonomy.ClassOperatorRule || it.Protection.Rule != "keep-memory" {
		t.Errorf("rule protection: %+v", it.Protection)
	}
	// multiplexer override: tmux is a detached non-worker → unknown, not protected
	want(t, r, 1401, taxonomy.VerdictUnknown)
}

func TestLinuxStyleSubreaper(t *testing.T) {
	sysd := fp(1500, 1, "/usr/lib/systemd/systemd", []string{"/usr/lib/systemd/systemd", "--user"})
	o := orphanMCP(1501, "CLAUDECODE")
	o.PPID = 1500
	s := proc.NewFakeSnapshot(self, 501, time.Now(), sysd, o)
	s.SubreaperPIDs[1500] = true
	s.ServiceMapAvailable = false
	s.ServiceMapError = "not available on linux"
	if it := Classify(s, nil).Items[1501]; it.Lineage != LineageDetached || it.Verdict != taxonomy.VerdictUnknown {
		t.Errorf("linux subreaper orphan: lineage %s verdict %s", it.Lineage, it.Verdict)
	}
}

func TestHarnessBrowserProtected(t *testing.T) {
	sess := fp(1600, 8999, "~/.local/bin/claude", []string{"claude"})
	chrome := fp(1601, 1600, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--headless"})
	helper := fp(1602, 1601, "/x/Google Chrome Helper (Renderer)", []string{"Google Chrome Helper (Renderer)", "--type=renderer"})
	r := classify(t, nil, sess, chrome, helper)
	if it := want(t, r, 1601, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassHarnessBrowser {
		t.Errorf("class %s", it.Protection.Class)
	}
	want(t, r, 1602, taxonomy.VerdictProtected)
}

// FR-012: attached agent subprocesses of a live session are protected.
func TestLiveSessionChildProtected(t *testing.T) {
	sess := fp(1700, 8999, "~/.local/bin/claude", []string{"claude"})
	sh := fp(1701, 1700, "/bin/zsh", []string{"zsh", "-c", "make"})
	mk := fp(1702, 1701, "/usr/bin/make", []string{"make"})
	plain := fp(1703, 8999, "/usr/bin/vim", []string{"vim"})
	r := classify(t, nil, sess, sh, mk, plain)
	for _, pid := range []int{1701, 1702} {
		if it := want(t, r, pid, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassLiveSessionChild {
			t.Errorf("pid %d class %s", pid, it.Protection.Class)
		}
	}
	want(t, r, 1703, taxonomy.VerdictNotAgent)
	// Attached to a non-agent parent stays in-use.
	dev := fp(1800, 8999, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js"})
	r2 := classify(t, nil, dev)
	want(t, r2, 1800, taxonomy.VerdictInUse)
}

// An npm-exec launcher root with the real MCP server as its child is one orphan tree.
func TestOrphanLauncherTree(t *testing.T) {
	root := orphanMCP(1900, "CLAUDECODE")
	server := fp(1901, 1900, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, "CLAUDECODE")
	r := classify(t, nil, root, server)
	want(t, r, 1900, taxonomy.VerdictOrphanCandidate)
	if it := want(t, r, 1901, taxonomy.VerdictOrphanCandidate); it.TreeRoot != 1900 {
		t.Errorf("tree root %d", it.TreeRoot)
	}
}

// R2: absolute executable rules match raw (unshortened) paths.
func TestRuleMatchesRawHomePath(t *testing.T) {
	pol, err := policy.Parse([]byte("version = 1\n[[protect]]\nname = \"w\"\nexecutable = \"/home/op/bin/worker\"\nreason = \"keep\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := orphanMCP(2000, "CLAUDECODE")
	p.Executable = "/home/op/bin/worker"
	if it := classify(t, pol, p).Items[2000]; it.Verdict != taxonomy.VerdictProtected {
		t.Errorf("absolute rule did not match raw path: %s", it.Verdict)
	}
	pol2, _ := policy.Parse([]byte("version = 1\n[[protect]]\nname = \"w\"\nexecutable = \"~/bin/worker\"\nreason = \"keep\"\n"))
	pol2.ExpandHome("/home/op")
	if it := classify(t, pol2, p).Items[2000]; it.Verdict != taxonomy.VerdictProtected {
		t.Errorf("tilde rule did not match after expansion: %s", it.Verdict)
	}
}

// R3: young or non-worker descendants block the whole tree.
func TestTreeDescendantEligibility(t *testing.T) {
	root := orphanMCP(2100, "CLAUDECODE")
	young := fp(2101, 2100, "/opt/homebrew/bin/node", []string{"node", "w.js"})
	young.StartTime = time.Now().Add(-30 * time.Second)
	r := classify(t, nil, root, young)
	want(t, r, 2100, taxonomy.VerdictUnknown)
	if r.Items[2101].Verdict == taxonomy.VerdictOrphanCandidate {
		t.Error("young descendant promoted")
	}
	root2 := orphanMCP(2200, "CLAUDECODE")
	sess := fp(2201, 2200, "~/.local/bin/claude", []string{"claude"})
	r2 := classify(t, nil, root2, sess)
	want(t, r2, 2200, taxonomy.VerdictUnknown)
	if r2.Items[2201].Verdict == taxonomy.VerdictOrphanCandidate {
		t.Error("session descendant promoted")
	}
}

// Pass 2: the tool and its ancestors are protected even when unrecognised.
func TestStandaloneSelfProtected(t *testing.T) {
	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper", "scan"})
	shell := fp(8999, 8998, "/bin/zsh", []string{"zsh"})
	term := fp(8998, 1, "/Applications/Utilities/Terminal.app/Contents/MacOS/Terminal", nil)
	r := Classify(proc.NewFakeSnapshot(self, 501, time.Now(), me, shell, term), nil)
	for _, pid := range []int{self, 8999, 8998} {
		if it := r.Items[pid]; it.Verdict != taxonomy.VerdictProtected || it.Protection.Class != taxonomy.ClassSelf {
			t.Errorf("pid %d: %s", pid, it.Verdict)
		}
	}
}

// Pass 2: promoted tree members carry the full eligibility evidence.
func TestTreeMemberEvidence(t *testing.T) {
	root := orphanMCP(2300, "CLAUDECODE")
	child := fp(2301, 2300, "/opt/homebrew/bin/node", []string{"node", "worker.js"})
	it := want(t, classify(t, nil, root, child), 2301, taxonomy.VerdictOrphanCandidate)
	codes := map[string]bool{}
	for _, e := range it.Evidence {
		codes[e.Code] = true
	}
	for _, c := range []string{"orphan-tree", "details", "owned", "not-service", "idle", "past-grace", "no-tty", "worker-role", "no-protection"} {
		if !codes[c] {
			t.Errorf("member evidence missing %q: %+v", c, it.Evidence)
		}
	}
}

// Pass 3: env identifier values and service labels are redacted in evidence;
// candidates carry positive details evidence.
func TestIdentifierRedactionAndDetailsEvidence(t *testing.T) {
	p := orphanMCP(2400, "CLAUDECODE")
	p.LaunchedUnder = "[REDACTED]" // collectors redact the raw env value before storing it
	it := want(t, classify(t, nil, p), 2400, taxonomy.VerdictOrphanCandidate)
	found := false
	for _, e := range it.Evidence {
		if e.Code == "details" && e.Effect == Supports {
			found = true
		}
	}
	if !found {
		t.Error("candidate lacks supporting details evidence")
	}
	svc := orphanMCP(2401, "CLAUDECODE")
	svc.ServiceLabel = "com.example.sk-proj-ABCDEFGHIJKLMNOPQRSTUV123"
	it2 := want(t, classify(t, nil, svc), 2401, taxonomy.VerdictProtected)
	if strings.Contains(it2.Reason, "sk-proj-ABCDEFGHIJKLMNOPQRSTUV123") {
		t.Errorf("service label leaked: %s", it2.Reason)
	}
}

// Pass 4: agent children of a live multiplexer are protected.
func TestMultiplexerChildProtected(t *testing.T) {
	tm := fp(2500, 1, "/opt/homebrew/bin/tmux", []string{"tmux"})
	sh := fp(2501, 2500, "/bin/zsh", []string{"zsh"})
	dev := fp(2502, 2501, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js"})
	it := want(t, classify(t, nil, tm, sh, dev), 2502, taxonomy.VerdictProtected)
	if it.Protection.Class != taxonomy.ClassMultiplexer {
		t.Errorf("class %s", it.Protection.Class)
	}
	pol, _ := policy.Parse([]byte("version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"multiplexer\"\nreason = \"r\"\n"))
	want(t, classify(t, pol, tm, sh, dev), 2502, taxonomy.VerdictInUse)
}

// Pass 5: a detached supervisor session still protects marked children.
func TestDetachedSupervisorProtects(t *testing.T) {
	sup := fp(2600, 1, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "gateway", "run"})
	helper := fp(2601, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	if it := want(t, classify(t, nil, sup, helper), 2601, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassHarnessSupervised {
		t.Errorf("class %s", it.Protection.Class)
	}
}

// Pass 5: operator rules protect executables unknown to built-in recognition.
func TestRuleProtectsUnrecognised(t *testing.T) {
	pol, err := policy.Parse([]byte("version = 1\n[[protect]]\nname = \"backup\"\nexecutable = \"/usr/local/bin/backupd\"\nreason = \"nightly\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	b := fp(2700, 1, "/usr/local/bin/backupd", []string{"backupd"})
	it := want(t, classify(t, pol, b), 2700, taxonomy.VerdictProtected)
	if !it.AgentRelated || it.Protection.Rule != "backup" {
		t.Errorf("rule protection not visible: %+v", it.Protection)
	}
}

// Pass 6: an overridden service is not described as unmanaged.
func TestOverriddenServiceEvidence(t *testing.T) {
	pol, _ := policy.Parse([]byte("version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"service\"\nreason = \"r\"\n"))
	p := orphanMCP(2800, "CLAUDECODE")
	p.ServiceLabel = "com.example.old-agent"
	it := classify(t, pol, p).Items[2800]
	for _, e := range it.Evidence {
		if e.Code == "not-service" {
			t.Errorf("claims not-service for a service job: %+v", it.Evidence)
		}
	}
	found := false
	for _, e := range it.Evidence {
		if e.Code == "service-overridden" {
			found = true
		}
	}
	if !found {
		t.Errorf("override not recorded: %+v", it.Evidence)
	}
}

// Pass 6: a multiplexer's session shells are protected; deeper descendants are not made agents.
func TestMultiplexerSessionShell(t *testing.T) {
	tm := fp(2900, 1, "/opt/homebrew/bin/tmux", []string{"tmux"})
	sh := fp(2901, 2900, "/bin/zsh", []string{"zsh"})
	vim := fp(2902, 2901, "/usr/bin/vim", []string{"vim"})
	r := classify(t, nil, tm, sh, vim)
	if it := want(t, r, 2901, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassMultiplexer {
		t.Errorf("class %s", it.Protection.Class)
	}
	want(t, r, 2902, taxonomy.VerdictNotAgent)
}

// Pass 7: only a same-user supervisor protects marked children.
func TestSupervisorMustShareUID(t *testing.T) {
	sup := fp(3000, 1, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "gateway"})
	sup.UID = 0
	sup.DetailsReadable = false
	helper := fp(3001, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	want(t, classify(t, nil, sup, helper), 3001, taxonomy.VerdictOrphanCandidate)
}

// Pass 8: a zombie harness session is not a live supervisor.
func TestZombieSupervisorIgnored(t *testing.T) {
	sup := fp(3100, 1, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "gateway"})
	sup.State = proc.StateZombie
	helper := fp(3101, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	want(t, classify(t, nil, sup, helper), 3101, taxonomy.VerdictOrphanCandidate)
}

// Pass 9: a service label on a gateway does not shadow gateway protection.
func TestServiceLabelledGatewayProtectsChildren(t *testing.T) {
	gw := fp(3200, 1, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/openclaw/dist/index.js", "gateway"})
	gw.ServiceLabel = "ai.openclaw.gateway"
	child := fp(3201, 3200, "/bin/sh", []string{"sh"}, "OPENCLAW_SERVICE_MARKER")
	pol, _ := policy.Parse([]byte("version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"live-session-child\"\nreason = \"r\"\n"))
	if it := want(t, classify(t, pol, gw, child), 3201, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassGateway {
		t.Errorf("class %s", it.Protection.Class)
	}
}

// Pass 10: a stopped (not exited) supervisor still protects; a changed child blocks its tree.
func TestStoppedSupervisorAndChangedChild(t *testing.T) {
	sup := fp(3300, 1, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "gateway"})
	sup.State = proc.StateStopped
	helper := fp(3301, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	want(t, classify(t, nil, sup, helper), 3301, taxonomy.VerdictProtected)

	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper"})
	sh := fp(8999, 1, "/bin/zsh", []string{"zsh"})
	root := orphanMCP(3400, "CLAUDECODE")
	s := proc.NewFakeSnapshot(self, 501, time.Now(), me, sh, root)
	s.Changed[3401] = true
	s.ChangedPPID[3401] = 3400
	if it := Classify(s, nil).Items[3400]; it.Verdict != taxonomy.VerdictUnknown {
		t.Errorf("root with changed child: %s (%s)", it.Verdict, it.Reason)
	}
}

// Pass 12: late descendants block trees; terminals reach their class (and its override).
func TestLateDescendantAndTerminal(t *testing.T) {
	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper"})
	sh := fp(8999, 1, "/bin/zsh", []string{"zsh"})
	root := orphanMCP(3500, "CLAUDECODE")
	s := proc.NewFakeSnapshot(self, 501, time.Now(), me, sh, root)
	s.LatePPID[3501] = 3500
	if it := Classify(s, nil).Items[3500]; it.Verdict != taxonomy.VerdictUnknown {
		t.Errorf("late child: %s", it.Verdict)
	}
	term := fp(3600, 1, "/Applications/iTerm.app/Contents/MacOS/iTerm2", nil)
	if it := want(t, classify(t, nil, term), 3600, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassTerminal {
		t.Errorf("terminal class %s", it.Protection.Class)
	}
	pol, _ := policy.Parse([]byte("version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"terminal\"\nreason = \"r\"\n"))
	if it := classify(t, pol, term).Items[3600]; it.Verdict == taxonomy.VerdictProtected {
		t.Errorf("terminal override not honoured: %s", it.Verdict)
	}
}

// Pass 15: a supervised-marked or protected descendant blocks orphan-tree promotion.
func TestSupervisedDescendantBlocksTree(t *testing.T) {
	sup := fp(3700, 8999, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "gateway"})
	root := orphanMCP(3701, "CLAUDECODE")
	child := fp(3702, 3701, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	r := classify(t, nil, sup, root, child)
	if it := r.Items[3701]; it.Verdict == taxonomy.VerdictOrphanCandidate {
		t.Errorf("root promoted despite supervised descendant: %s", it.Reason)
	}
	if it := r.Items[3702]; it.Verdict == taxonomy.VerdictOrphanCandidate {
		t.Error("supervised descendant promoted")
	}
	// Without a running supervisor the same tree is eligible.
	r2 := classify(t, nil, orphanMCP(3801, "CLAUDECODE"), fp(3802, 3801, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN"))
	want(t, r2, 3801, taxonomy.VerdictOrphanCandidate)
}

// Pass 19: a detached process from a multiplexer pane is protected.
func TestPaneMarkerProtected(t *testing.T) {
	p := fp(3900, 1, "/usr/bin/make", []string{"make"}, "TMUX")
	if it := want(t, classify(t, nil, p), 3900, taxonomy.VerdictProtected); it.Protection.Class != taxonomy.ClassMultiplexer {
		t.Errorf("class %s", it.Protection.Class)
	}
}

// Pass 21 (design): a pane marker does not shield a recognised agent worker
// whose session is gone; it only covers otherwise-unrecognised processes.
func TestPaneMarkerDoesNotShieldAgentWorker(t *testing.T) {
	w := orphanMCP(4000, "CLAUDECODE", "TMUX")
	want(t, classify(t, nil, w), 4000, taxonomy.VerdictOrphanCandidate)
}

// Pass 22: another user's unreadable interpreter is protected, not not-agent.
func TestForeignUnreadableProtected(t *testing.T) {
	n := fp(4100, 1, "node", nil)
	n.UID = 0
	n.DetailsReadable = false
	n.ReadError = "owned by another user"
	it := want(t, classify(t, nil, n), 4100, taxonomy.VerdictProtected)
	if it.Protection.Class != taxonomy.ClassOtherUser {
		t.Errorf("class %s", it.Protection.Class)
	}
}

// Pass 23: a reused PID whose replacement joined the tree blocks the root.
func TestReplacementChildBlocksTree(t *testing.T) {
	me := fp(self, 8999, "/usr/local/bin/agent-reaper", []string{"agent-reaper"})
	sh := fp(8999, 1, "/bin/zsh", []string{"zsh"})
	root := orphanMCP(4200, "CLAUDECODE")
	s := proc.NewFakeSnapshot(self, 501, time.Now(), me, sh, root)
	s.Changed[4201] = true
	s.ChangedPPID[4201] = 77 // old process belonged elsewhere
	s.LatePPID[4201] = 4200  // its replacement is a child of the orphan root
	if it := Classify(s, nil).Items[4200]; it.Verdict != taxonomy.VerdictUnknown {
		t.Errorf("root: %s", it.Verdict)
	}
}

// Pass 25: an unreadable same-user process is unknown, not not-agent.
func TestUnreadableLocalUnknown(t *testing.T) {
	n := fp(4300, 1, "node", nil)
	n.DetailsReadable = false
	n.ReadError = "process details unreadable: invalid argument"
	it := want(t, classify(t, nil, n), 4300, taxonomy.VerdictUnknown)
	if len(it.Missing) == 0 {
		t.Error("missing evidence not recorded")
	}
}

// Pass 27: inherited operator-rule protection names the policy file.
func TestInheritedRuleSource(t *testing.T) {
	pol, _ := policy.Parse([]byte("version = 1\n[[protect]]\nname = \"b\"\nexecutable = \"backupd\"\nreason = \"r\"\n"))
	pol.Source = "/etc/agent-reaper/policy.toml"
	parent := fp(4400, 8999, "/usr/local/bin/backupd", []string{"backupd"}, "CLAUDECODE")
	child := fp(4401, 4400, "/bin/sh", []string{"sh"}, "CLAUDECODE")
	it := want(t, classify(t, pol, parent, child), 4401, taxonomy.VerdictProtected)
	if it.Protection.Source != pol.Source || it.Protection.Rule != "b" {
		t.Errorf("protection %+v", it.Protection)
	}
}

// Pass 29: identity from a rewritten process title never yields a candidate.
func TestTitleIdentityNotCandidate(t *testing.T) {
	titled := fp(4500, 1, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-memory"})
	it := want(t, classify(t, nil, titled), 4500, taxonomy.VerdictUnknown)
	if !it.FromTitle || it.Role != taxonomy.RoleMCPServer {
		t.Errorf("FromTitle=%v role=%s", it.FromTitle, it.Role)
	}
	// Real argv (not a title) still allows candidacy.
	real := fp(4501, 1, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@modelcontextprotocol/server-memory/dist/index.js"}, "CLAUDECODE")
	want(t, classify(t, nil, real), 4501, taxonomy.VerdictOrphanCandidate)
}
