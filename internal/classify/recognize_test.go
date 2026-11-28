package classify

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

func fp(pid, ppid int, exe string, argv []string, env ...string) *proc.Process {
	return proc.FakeProcess(pid, ppid, 501, exe, argv, env...)
}

func TestRecognizeOwnIdentity(t *testing.T) {
	cases := []struct {
		name    string
		p       *proc.Process
		harness taxonomy.Harness
		role    taxonomy.Role
	}{
		{"claude native", fp(10, 9, "~/.local/bin/claude", []string{"claude", "--resume"}), taxonomy.HarnessClaude, taxonomy.RoleSession},
		{"claude via node", fp(11, 9, "/opt/homebrew/bin/node", []string{"node", "/opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js"}), taxonomy.HarnessClaude, taxonomy.RoleSession},
		{"codex", fp(12, 9, "/opt/homebrew/bin/codex", []string{"codex", "exec", "hi"}), taxonomy.HarnessCodex, taxonomy.RoleSession},
		{"codex mcp-server", fp(13, 9, "/opt/homebrew/bin/codex", []string{"codex", "mcp-server"}), taxonomy.HarnessCodex, taxonomy.RoleMCPServer},
		{"openclaw gateway service", withService(fp(14, 1, "/opt/homebrew/bin/node", []string{"node", "/opt/homebrew/lib/node_modules/openclaw/dist/index.js", "gateway"}), "ai.openclaw.gateway"), taxonomy.HarnessOpenClaw, taxonomy.RoleGateway},
		{"openclaw cli", fp(15, 9, "/opt/homebrew/bin/node", []string{"node", "/opt/homebrew/lib/node_modules/openclaw/openclaw.mjs", "status"}), taxonomy.HarnessOpenClaw, taxonomy.RoleSession},
		{"hermes gateway", withService(fp(16, 1, "/usr/bin/python3", []string{"python3", "-I", "-c", "import x"}), "ai.hermes.gateway"), taxonomy.HarnessHermes, taxonomy.RoleGateway},
		{"hermes cli", fp(17, 9, "/usr/bin/python3", []string{"python3", "~/.local/bin/hermes", "status"}), taxonomy.HarnessHermes, taxonomy.RoleSession},
		{"herdr", fp(18, 9, "/opt/homebrew/bin/herdr", []string{"herdr", "server"}), taxonomy.HarnessHerdr, taxonomy.RoleMultiplexer},
		{"tmux", fp(19, 1, "/opt/homebrew/bin/tmux", []string{"tmux", "new", "-d"}), taxonomy.HarnessTmux, taxonomy.RoleMultiplexer},
		{"npx mcp", fp(20, 9, "/opt/homebrew/bin/node", []string{"npm exec @modelcontextprotocol/server-filesystem /tmp"}), taxonomy.HarnessMCP, taxonomy.RoleMCPServer},
		{"npx mcp argv", fp(21, 9, "/opt/homebrew/bin/node", []string{"node", "/opt/homebrew/bin/npx", "-y", "github-mcp-server"}), taxonomy.HarnessMCP, taxonomy.RoleMCPServer},
		{"uvx mcp", fp(22, 9, "~/.local/bin/uvx", []string{"uvx", "mcp-server-fetch"}), taxonomy.HarnessMCP, taxonomy.RoleMCPServer},
		{"subcommand mcp", fp(23, 9, "/usr/local/bin/cua-driver", []string{"cua-driver", "mcp"}), taxonomy.HarnessMCP, taxonomy.RoleMCPServer},
		{"headless chrome", fp(24, 1, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--headless=new", "--remote-debugging-port=9222"}), taxonomy.HarnessBrowser, taxonomy.RoleBrowser},
		{"playwright chromium", fp(25, 9, "~/Library/Caches/ms-playwright/chromium-1100/chrome-mac/Chromium.app/Contents/MacOS/Chromium", []string{"Chromium"}), taxonomy.HarnessBrowser, taxonomy.RoleBrowser},
		{"user chrome", fp(26, 1, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome"}), taxonomy.HarnessNone, taxonomy.RoleNone},
		{"vite", fp(27, 9, "/opt/homebrew/bin/node", []string{"node", "/w/node_modules/vite/bin/vite.js", "--port", "5173"}), taxonomy.HarnessDevServer, taxonomy.RoleDevServer},
		{"python http.server", fp(28, 9, "/usr/bin/python3", []string{"python3", "-m", "http.server", "8000"}), taxonomy.HarnessDevServer, taxonomy.RoleDevServer},
		{"esbuild service", fp(29, 9, "/w/node_modules/@esbuild/darwin-arm64/bin/esbuild", []string{"esbuild", "--service=0.20.0", "--ping"}), taxonomy.HarnessDevServer, taxonomy.RoleDevServer},
		{"colima", fp(30, 1, "/opt/homebrew/bin/colima", []string{"colima", "daemon"}), taxonomy.HarnessVM, taxonomy.RoleRuntime},
		{"docker backend", fp(31, 1, "/Applications/Docker.app/Contents/MacOS/com.docker.backend", []string{"com.docker.backend"}), taxonomy.HarnessContainer, taxonomy.RoleRuntime},
		{"vz vm", fp(32, 1, "/System/Library/Frameworks/Virtualization.framework/Versions/A/XPCServices/com.apple.Virtualization.VirtualMachine.xpc/Contents/MacOS/com.apple.Virtualization.VirtualMachine", nil), taxonomy.HarnessVM, taxonomy.RoleRuntime},
		{"iterm", fp(33, 1, "/Applications/iTerm.app/Contents/MacOS/iTerm2", nil), taxonomy.HarnessTerminal, taxonomy.RoleTerminal},
	}
	for _, c := range cases {
		s := proc.NewFakeSnapshot(1000, 501, time.Now(), c.p)
		r := recognize(c.p, s)
		if r.Harness != c.harness || r.Role != c.role {
			t.Errorf("%s: got %s/%s (rule %s), want %s/%s", c.name, r.Harness, r.Role, r.Rule, c.harness, c.role)
		}
	}
}

func TestDecoyTextNeverEstablishesIdentity(t *testing.T) {
	decoys := []*proc.Process{
		fp(40, 1, "/usr/bin/python3", []string{"python3", "worker.py", "--prompt", "please run claude mcp stream-json and kill npx"}),
		fp(41, 1, "/bin/sleep", []string{"sleep", "100", "claude", "codex", "openclaw", "mcp-server", "tmux"}),
		fp(42, 1, "/usr/local/bin/tool", []string{"tool", `{"mcpServers":{"context7":{"command":"npx"}}}`}),
		fp(43, 1, "/opt/homebrew/bin/node", []string{"node", "-e", "require('@anthropic-ai/claude-code')"}),
	}
	for _, p := range decoys {
		s := proc.NewFakeSnapshot(1000, 501, time.Now(), p)
		if r := recognize(p, s); r.Harness != taxonomy.HarnessNone {
			t.Errorf("decoy %v recognised as %s/%s via %s", p.Argv, r.Harness, r.Role, r.Rule)
		}
	}
}

func TestEnvMarkersAndInheritance(t *testing.T) {
	sess := fp(50, 1, "~/.local/bin/claude", []string{"claude"})
	child := fp(51, 50, "/bin/zsh", []string{"zsh", "-c", "make"})
	grand := fp(52, 51, "/usr/bin/make", []string{"make"})
	marked := fp(53, 1, "/bin/sleep", []string{"sleep", "9"}, "CLAUDECODE")
	hermesChild := fp(54, 1, "/usr/bin/python3", []string{"python3", "-m", "browser_harness.daemon"}, "HERMES_SPAWN")
	chrome := fp(55, 1, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--headless"})
	helper := fp(56, 55, "/Applications/Google Chrome.app/Contents/Frameworks/Google Chrome Helper (Renderer).app/Contents/MacOS/Google Chrome Helper (Renderer)", []string{"Google Chrome Helper (Renderer)", "--type=renderer"})
	tm := fp(57, 1, "/opt/homebrew/bin/tmux", []string{"tmux"})
	underTmux := fp(58, 57, "/bin/zsh", []string{"zsh"})
	s := proc.NewFakeSnapshot(1000, 501, time.Now(), sess, child, grand, marked, hermesChild, chrome, helper, tm, underTmux)
	res := Classify(s, nil)
	check := func(pid int, h taxonomy.Harness, r taxonomy.Role) {
		t.Helper()
		it := res.Items[pid]
		if it.Harness != h || it.Role != r {
			t.Errorf("pid %d: got %s/%s, want %s/%s", pid, it.Harness, it.Role, h, r)
		}
	}
	check(51, taxonomy.HarnessClaude, taxonomy.RoleSubprocess)
	check(52, taxonomy.HarnessClaude, taxonomy.RoleSubprocess)
	check(53, taxonomy.HarnessClaude, taxonomy.RoleSubprocess)
	check(54, taxonomy.HarnessHermes, taxonomy.RoleHelper)
	check(56, taxonomy.HarnessBrowser, taxonomy.RoleBrowser)
	check(58, taxonomy.HarnessTmux, taxonomy.RoleMultiplexer) // a multiplexer session
}

func withService(p *proc.Process, label string) *proc.Process {
	p.ServiceLabel = label
	p.LaunchedUnder = label
	return p
}

func TestServiceLabelNamespace(t *testing.T) {
	tunnel := withService(fp(60, 1, "/opt/homebrew/bin/cloudflared", []string{"cloudflared", "tunnel"}), "ai.openclaw.cloudflared")
	gw := withService(fp(61, 1, "/opt/homebrew/bin/node", []string{"node", "/x/index.js"}), "ai.openclaw.dev")
	wrapper := withService(fp(62, 1, "/usr/bin/osascript", []string{"osascript", "-e", "x"}), "ai.hermes.gateway")
	for _, c := range []struct {
		p    *proc.Process
		role taxonomy.Role
	}{{tunnel, taxonomy.RoleHelper}, {gw, taxonomy.RoleGateway}, {wrapper, taxonomy.RoleGateway}} {
		s := proc.NewFakeSnapshot(1000, 501, time.Now(), c.p)
		if r := recognize(c.p, s); r.Role != c.role {
			t.Errorf("%s: role %s want %s", c.p.Executable, r.Role, c.role)
		}
	}
}

// Pass 3: inline-eval forms never yield a program identity; native MCP binaries are recognised.
func TestInlineEvalAndNativeMCP(t *testing.T) {
	none := []*proc.Process{
		fp(70, 1, "/opt/homebrew/bin/node", []string{"node", "--eval=1", "github-mcp-server"}),
		fp(71, 1, "/usr/bin/python3", []string{"python3", "-cimport x", "mcp-server-fetch"}),
		fp(72, 1, "/opt/homebrew/bin/node", []string{"node", "-e=1", "vite"}),
	}
	for _, p := range none {
		s := proc.NewFakeSnapshot(1000, 501, time.Now(), p)
		if r := recognize(p, s); r.Harness != taxonomy.HarnessNone {
			t.Errorf("%v recognised as %s/%s", p.Argv, r.Harness, r.Role)
		}
	}
	req := fp(73, 9, "/opt/homebrew/bin/node", []string{"node", "-r", "ts-node/register", "/w/node_modules/vite/bin/vite.js"})
	if r := recognize(req, proc.NewFakeSnapshot(1000, 501, time.Now(), req)); r.Role != taxonomy.RoleDevServer {
		t.Errorf("value flag not skipped: %s/%s", r.Harness, r.Role)
	}
	mod := fp(74, 9, "/usr/bin/python3", []string{"python3", "-mhttp.server", "8000"})
	if r := recognize(mod, proc.NewFakeSnapshot(1000, 501, time.Now(), mod)); r.Role != taxonomy.RoleDevServer {
		t.Errorf("bundled -m: %s/%s", r.Harness, r.Role)
	}
	native := fp(75, 9, "/usr/local/bin/github-mcp-server", []string{"github-mcp-server", "stdio"}, "CLAUDECODE")
	if r := recognize(native, proc.NewFakeSnapshot(1000, 501, time.Now(), native)); r.Role != taxonomy.RoleMCPServer || r.Harness != taxonomy.HarnessClaude {
		t.Errorf("native MCP: %s/%s", r.Harness, r.Role)
	}
}

// Pass 5: an orphaned automation-browser helper remains recognisable.
func TestOrphanedAutomationHelper(t *testing.T) {
	h := fp(80, 1, "~/Library/Caches/ms-playwright/chromium-1100/chrome-mac/Chromium.app/Contents/Frameworks/Chromium Framework.framework/Helpers/Chromium Helper (Renderer).app/Contents/MacOS/Chromium Helper (Renderer)", []string{"Chromium Helper (Renderer)", "--type=renderer"})
	if r := recognize(h, proc.NewFakeSnapshot(1000, 501, time.Now(), h)); r.Role != taxonomy.RoleBrowser {
		t.Errorf("got %s/%s", r.Harness, r.Role)
	}
	user := fp(81, 1, "/Applications/Google Chrome.app/Contents/Frameworks/Google Chrome Helper (Renderer)", []string{"Google Chrome Helper (Renderer)", "--type=renderer"})
	if r := recognize(user, proc.NewFakeSnapshot(1000, 501, time.Now(), user)); r.Harness != taxonomy.HarnessNone {
		t.Errorf("user chrome helper recognised: %s", r.Harness)
	}
}

// Pass 7: an option's value is never a subcommand.
func TestOptionValueNotSubcommand(t *testing.T) {
	for _, p := range []*proc.Process{
		fp(90, 1, "/opt/homebrew/bin/node", []string{"node", "worker.js", "--format", "mcp"}),
		fp(91, 1, "/opt/homebrew/bin/node", []string{"node", "/x/openclaw/dist/index.js", "--mode", "gateway"}),
		fp(92, 1, "/usr/bin/ruby", []string{"ruby", "/x/bin/rails", "-e", "production", "server"}),
	} {
		r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p))
		if r.Role == taxonomy.RoleMCPServer || r.Role == taxonomy.RoleGateway || r.Role == taxonomy.RoleDevServer {
			t.Errorf("%v: option value used as subcommand -> %s/%s", p.Argv, r.Harness, r.Role)
		}
	}
	ok := fp(93, 1, "/opt/homebrew/bin/node", []string{"node", "/x/openclaw/dist/index.js", "gateway", "--port", "1"})
	if r := recognize(ok, proc.NewFakeSnapshot(1000, 501, time.Now(), ok)); r.Role != taxonomy.RoleGateway {
		t.Errorf("immediate subcommand not recognised: %s", r.Role)
	}
}

// Pass 9: multipurpose CLIs count as dev servers only for server subcommands.
func TestMultipurposeCLISubcommands(t *testing.T) {
	cases := []struct {
		argv []string
		dev  bool
	}{
		{[]string{"node", "/w/node_modules/next/dist/bin/next", "build"}, false},
		{[]string{"node", "/w/node_modules/next/dist/bin/next", "dev"}, true},
		{[]string{"node", "/w/node_modules/vite/bin/vite.js", "build"}, false},
		{[]string{"node", "/w/node_modules/vite/bin/vite.js"}, true},
		{[]string{"node", "/w/node_modules/wrangler/bin/wrangler.js", "deploy"}, false},
		{[]string{"node", "/w/node_modules/wrangler/bin/wrangler.js", "dev"}, true},
		{[]string{"python3", "-m", "flask", "routes"}, false},
		{[]string{"/usr/local/bin/uvicorn", "app:main"}, false}, // native binary: not an interpreter script
		{[]string{"python3", "-m", "uvicorn", "app:main"}, true},
	}
	for i, c := range cases {
		exe := "/opt/homebrew/bin/node"
		if strings.HasPrefix(c.argv[0], "python") {
			exe = "/usr/bin/python3"
		} else if strings.HasPrefix(c.argv[0], "/") {
			exe = c.argv[0]
		}
		p := fp(100+i, 9, exe, c.argv)
		r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p))
		if (r.Role == taxonomy.RoleDevServer) != c.dev {
			t.Errorf("%v: role %s, want dev=%v", c.argv, r.Role, c.dev)
		}
	}
}

// Pass 11: option operands are consumed per interpreter/launcher; unknown
// options fail closed (no identity).
func TestOptionArityFailClosed(t *testing.T) {
	none := [][]string{
		{"npm", "exec", "--package", "some-mcp-server", "--", "sleep", "3600"},
		{"ruby", "-I", "some-mcp-server", "worker.rb"},
		{"node", "--unknown-short", "x"},
		{"python3", "-Z", "some-mcp-server"},
		{"npx", "--weird-flag", "some-mcp-server"},
		{"uvx", "--from", "some-mcp-server", "tool"},
		{"perl", "-Isome-mcp-server", "w.pl"},
	}
	exes := map[string]string{"npm": "/opt/homebrew/bin/npm", "ruby": "/usr/bin/ruby", "node": "/opt/homebrew/bin/node", "python3": "/usr/bin/python3", "npx": "/opt/homebrew/bin/npx", "uvx": "/usr/local/bin/uvx", "perl": "/usr/bin/perl"}
	for i, argv := range none {
		p := fp(200+i, 9, exes[argv[0]], argv)
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Role == taxonomy.RoleMCPServer {
			t.Errorf("%v recognised as MCP via an option operand", argv)
		}
	}
	yes := [][]string{
		{"npx", "-y", "--package", "@modelcontextprotocol/server-memory", "mcp-server-memory"},
		{"uvx", "--python", "3.12", "mcp-server-fetch"},
		{"python3", "-uB", "-m", "mcp_server_git"},
		{"node", "--max-old-space-size=4096", "-r", "x/register", "/w/node_modules/some-mcp-server/index.js"},
		{"pipx", "run", "--spec", "pkg", "mcp-thing"},
	}
	yexes := map[string]string{"npx": "/opt/homebrew/bin/npx", "uvx": "/usr/local/bin/uvx", "python3": "/usr/bin/python3", "node": "/opt/homebrew/bin/node", "pipx": "/usr/local/bin/pipx"}
	for i, argv := range yes {
		p := fp(300+i, 9, yexes[argv[0]], argv)
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Role != taxonomy.RoleMCPServer {
			t.Errorf("%v: want MCP, got %s/%s", argv, r.Harness, r.Role)
		}
	}
}

// Pass 12: native openclaw gateway, versioned packages, terminals.
func TestNativeGatewayVersionedPackages(t *testing.T) {
	gw := fp(400, 1, "/opt/homebrew/bin/openclaw", []string{"openclaw", "gateway", "--port", "18789"})
	if r := recognize(gw, proc.NewFakeSnapshot(1000, 501, time.Now(), gw)); r.Role != taxonomy.RoleGateway {
		t.Errorf("native gateway: %s", r.Role)
	}
	for _, c := range []struct {
		argv []string
		h    taxonomy.Harness
	}{
		{[]string{"npx", "@openai/codex@latest"}, taxonomy.HarnessCodex},
		{[]string{"npx", "-y", "@anthropic-ai/claude-code@1.2.3"}, taxonomy.HarnessClaude},
	} {
		p := fp(401, 9, "/opt/homebrew/bin/npx", c.argv)
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Harness != c.h {
			t.Errorf("%v: %s", c.argv, r.Harness)
		}
	}
	if packageName("@scope/pkg@1") != "@scope/pkg" || packageName("vite@5") != "vite" || packageName("@scope/pkg") != "@scope/pkg" {
		t.Error("packageName")
	}
}

// Pass 13: flask global options, managed browser profiles, codex npm marker.
func TestFlaskOptionsManagedProfileCodexMarker(t *testing.T) {
	fl := fp(500, 9, "/usr/bin/python3", []string{"python3", "-m", "flask", "--app", "myapp", "run"})
	if r := recognize(fl, proc.NewFakeSnapshot(1000, 501, time.Now(), fl)); r.Role != taxonomy.RoleDevServer {
		t.Errorf("flask --app run: %s", r.Role)
	}
	routes := fp(501, 9, "/usr/bin/python3", []string{"python3", "-m", "flask", "--app", "myapp", "routes"})
	if r := recognize(routes, proc.NewFakeSnapshot(1000, 501, time.Now(), routes)); r.Role == taxonomy.RoleDevServer {
		t.Error("flask routes is not a server")
	}
	ch := fp(502, 1, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--user-data-dir=/Users/x/.openclaw-stable/browser/main/user-data"})
	if r := recognize(ch, proc.NewFakeSnapshot(1000, 501, time.Now(), ch)); r.Role != taxonomy.RoleBrowser {
		t.Errorf("managed profile chrome: %s", r.Role)
	}
	user := fp(503, 1, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", []string{"Google Chrome", "--user-data-dir=/Users/x/Library/Application Support/Google/Chrome"})
	if r := recognize(user, proc.NewFakeSnapshot(1000, 501, time.Now(), user)); r.Harness != taxonomy.HarnessNone {
		t.Errorf("user chrome profile recognised: %s", r.Harness)
	}
	cx := fp(504, 1, "/usr/bin/make", []string{"make"}, "CODEX_MANAGED_BY_NPM")
	if r := recognize(cx, proc.NewFakeSnapshot(1000, 501, time.Now(), cx)); r.Harness != taxonomy.HarnessCodex {
		t.Errorf("codex npm marker: %s", r.Harness)
	}
}

// Pass 14: unlisted node long options fail closed; vite/parcel options before
// the subcommand are modelled (unparseable => not a server).
func TestNodeLongOptionsAndViteOptions(t *testing.T) {
	bad := fp(600, 1, "/opt/homebrew/bin/node", []string{"node", "--cpu-prof", "--cpu-prof-dir", "/tmp/mcp-data", "app.js"})
	if r := recognize(bad, proc.NewFakeSnapshot(1000, 501, time.Now(), bad)); r.Role == taxonomy.RoleMCPServer {
		t.Error("value-taking long option operand used as script")
	}
	unk := fp(601, 1, "/opt/homebrew/bin/node", []string{"node", "--some-future-flag", "/tmp/some-mcp-server.js"})
	if r := recognize(unk, proc.NewFakeSnapshot(1000, 501, time.Now(), unk)); r.Harness != taxonomy.HarnessNone {
		t.Errorf("unknown long option must fail closed: %s", r.Harness)
	}
	ok := fp(602, 9, "/opt/homebrew/bin/node", []string{"node", "--no-warnings", "--max-old-space-size=4096", "/opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js"})
	if r := recognize(ok, proc.NewFakeSnapshot(1000, 501, time.Now(), ok)); r.Harness != taxonomy.HarnessClaude {
		t.Errorf("known options must still allow recognition: %s", r.Harness)
	}
	for argv, dev := range map[string]bool{
		"vite --config vite.config.js build": false,
		"vite --port 3000":                   true,
		"vite --mystery x":                   false,
		"vite":                               true,
	} {
		args := append([]string{"node", "/w/node_modules/vite/bin/vite.js"}, strings.Fields(argv)[1:]...)
		p := fp(603, 9, "/opt/homebrew/bin/node", args)
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); (r.Role == taxonomy.RoleDevServer) != dev {
			t.Errorf("%q: dev=%v want %v", argv, r.Role == taxonomy.RoleDevServer, dev)
		}
	}
}

// Pass 18: an interpreter whose path contains spaces is not mistaken for a title.
func TestInterpreterPathWithSpaces(t *testing.T) {
	p := fp(700, 9, "/Users/me/My Tools/node", []string{"/Users/me/My Tools/node", "/opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js"})
	if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Harness != taxonomy.HarnessClaude {
		t.Errorf("got %s/%s", r.Harness, r.Role)
	}
}

// Pass 19: rules never echo raw argv; documented marker keys are recognised.
func TestRuleVocabularyAndMarkers(t *testing.T) {
	m := fp(800, 9, "/usr/bin/python3", []string{"python3", "-m", "mcp_hunter2secret"})
	if r := recognize(m, proc.NewFakeSnapshot(1000, 501, time.Now(), m)); strings.Contains(r.Rule, "hunter2") || r.Role != taxonomy.RoleMCPServer {
		t.Errorf("rule %q role %s", r.Rule, r.Role)
	}
	for key, h := range map[string]taxonomy.Harness{"OPENCLAW_LAUNCHD_LABEL": taxonomy.HarnessOpenClaw, "TMUX": taxonomy.HarnessTmux, "HERDR_ENV": taxonomy.HarnessHerdr} {
		p := fp(801, 1, "/usr/bin/make", []string{"make"}, key)
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Harness != h {
			t.Errorf("%s: %s", key, r.Harness)
		}
	}
	hh := fp(802, 1, "/usr/bin/make", []string{"make"}, "HERMES_HOME")
	if r := recognize(hh, proc.NewFakeSnapshot(1000, 501, time.Now(), hh)); r.Harness != taxonomy.HarnessNone {
		t.Errorf("HERMES_HOME must not be a marker: %s", r.Harness)
	}
}

// Pass 27: orphaned helpers with automation flags are recognised.
func TestHelperAutomationFlags(t *testing.T) {
	h := fp(900, 1, "/Applications/Google Chrome.app/Contents/Frameworks/Google Chrome Helper (Renderer)", []string{"Google Chrome Helper (Renderer)", "--type=renderer", "--remote-debugging-port=9222"})
	if r := recognize(h, proc.NewFakeSnapshot(1000, 501, time.Now(), h)); r.Role != taxonomy.RoleBrowser {
		t.Errorf("got %s/%s", r.Harness, r.Role)
	}
}

// Pass 28: an "mcp" argument alone never makes an MCP server; only known
// browser helpers count as browsers.
func TestGenericMCPArgumentAndHelperNames(t *testing.T) {
	for _, p := range []*proc.Process{
		fp(1000, 1, "/usr/local/bin/tool", []string{"tool", "mcp"}),
		fp(1001, 1, "/usr/bin/python3", []string{"python3", "worker.py", "mcp"}),
		fp(1002, 1, "/usr/local/bin/Sync Helper", []string{"Sync Helper", "--headless"}),
	} {
		if r := recognize(p, proc.NewFakeSnapshot(1000, 501, time.Now(), p)); r.Harness != taxonomy.HarnessNone {
			t.Errorf("%v recognised as %s/%s", p.Argv, r.Harness, r.Role)
		}
	}
	cua := fp(1003, 9, "/usr/local/bin/cua-driver", []string{"cua-driver", "mcp"})
	if r := recognize(cua, proc.NewFakeSnapshot(1000, 501, time.Now(), cua)); r.Role != taxonomy.RoleMCPServer {
		t.Errorf("known MCP subcommand executable: %s", r.Role)
	}
}
