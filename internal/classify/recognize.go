// Package classify recognises agent harnesses and roles and assigns each
// process an evidence-backed verdict. It is pure: no I/O, no side effects.
package classify

import (
	"path"
	"regexp"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Recognition is a process's harness and role (data-model.md Recognition).
type Recognition struct {
	Harness   taxonomy.Harness
	Role      taxonomy.Role
	Rule      string
	Inherited bool
}

var none = Recognition{Harness: taxonomy.HarnessNone, Role: taxonomy.RoleNone}

var (
	interpreterRe = regexp.MustCompile(`^(node|nodejs|python[0-9.]*|bun|deno|ruby|perl)$`)
	mcpTokenRe    = regexp.MustCompile(`(?i)(^|[@/_.\-])mcp([_.\-]|$)|modelcontextprotocol`)
	versionRe     = regexp.MustCompile(`@[^/]*$`)
)

// Environment marker keys set by harnesses for their children (key names only).
var envMarkers = []struct {
	key     string
	harness taxonomy.Harness
	role    taxonomy.Role
}{
	{"CLAUDECODE", taxonomy.HarnessClaude, taxonomy.RoleSubprocess},
	{"CLAUDE_CODE_ENTRYPOINT", taxonomy.HarnessClaude, taxonomy.RoleSubprocess},
	{"CODEX_SANDBOX", taxonomy.HarnessCodex, taxonomy.RoleSubprocess},
	{"CODEX_SANDBOX_NETWORK_DISABLED", taxonomy.HarnessCodex, taxonomy.RoleSubprocess},
	{"OPENCLAW_SERVICE_MARKER", taxonomy.HarnessOpenClaw, taxonomy.RoleHelper},
	{"HERMES_SPAWN", taxonomy.HarnessHermes, taxonomy.RoleHelper},
	{"HERMES_SUPERVISED_CHILD", taxonomy.HarnessHermes, taxonomy.RoleHelper},
	{"HERMES_SESSION_ID", taxonomy.HarnessHermes, taxonomy.RoleSubprocess},
}

// SupervisedChildMarkers are marker keys meaning "a harness supervisor keeps
// this process on purpose" (research R5).
var SupervisedChildMarkers = map[string]taxonomy.Harness{
	"HERMES_SPAWN":            taxonomy.HarnessHermes,
	"HERMES_SUPERVISED_CHILD": taxonomy.HarnessHermes,
	"OPENCLAW_SERVICE_MARKER": taxonomy.HarnessOpenClaw,
}

var serviceHarness = map[string]taxonomy.Harness{
	"ai.openclaw.": taxonomy.HarnessOpenClaw,
	"ai.hermes.":   taxonomy.HarnessHermes,
}

// devServer describes when a multipurpose CLI is running a server: allow lists
// the server subcommands ("" = no subcommand); deny lists non-server ones; a
// rule with neither means every invocation is a server.
type devServer struct{ allow, deny map[string]bool }

func set(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

var devServers = map[string]devServer{
	"vite":               {deny: set("build", "optimize")},
	"parcel":             {deny: set("build")},
	"next":               {allow: set("dev", "start")},
	"nuxt":               {allow: set("dev", "preview", "start")},
	"nuxi":               {allow: set("dev", "preview", "start")},
	"astro":              {allow: set("dev", "preview")},
	"webpack":            {allow: set("serve", "s")},
	"webpack-dev-server": {},
	"remix":              {allow: set("dev")},
	"wrangler":           {allow: set("dev")},
	"http-server":        {},
	"serve":              {},
	"uvicorn":            {},
	"gunicorn":           {},
	"flask":              {allow: set("run")},
	"http.server":        {},
	"rails":              {allow: set("server", "s")},
}

// serves reports whether name with the given immediate subcommand runs a server.
func serves(name string, positionals []string) bool {
	d, ok := devServers[name]
	if !ok {
		return false
	}
	sub := ""
	if len(positionals) > 0 {
		sub = positionals[0]
	}
	switch {
	case d.allow != nil:
		return d.allow[sub]
	case d.deny != nil:
		return !d.deny[sub]
	}
	return true
}

var runtimes = map[string]taxonomy.Harness{
	"com.docker.backend": taxonomy.HarnessContainer, "com.docker.vmnetd": taxonomy.HarnessContainer,
	"com.docker.build": taxonomy.HarnessContainer, "docker desktop": taxonomy.HarnessContainer,
	"dockerd": taxonomy.HarnessContainer, "containerd": taxonomy.HarnessContainer,
	"colima": taxonomy.HarnessVM, "limactl": taxonomy.HarnessVM, "lima": taxonomy.HarnessVM,
	"qemu-system-aarch64": taxonomy.HarnessVM, "qemu-system-x86_64": taxonomy.HarnessVM,
	"vfkit": taxonomy.HarnessVM, "krunkit": taxonomy.HarnessVM, "orbstack": taxonomy.HarnessVM,
	"orbstack helper": taxonomy.HarnessVM, "com.apple.virtualization.virtualmachine": taxonomy.HarnessVM,
}

var terminals = map[string]bool{
	"terminal": true, "iterm2": true, "ghostty": true, "wezterm": true, "wezterm-gui": true,
	"alacritty": true, "kitty": true, "warp": true,
}

var multiplexers = map[string]taxonomy.Harness{
	"tmux": taxonomy.HarnessTmux, "screen": taxonomy.HarnessScreen, "zellij": taxonomy.HarnessZellij,
	"herdr": taxonomy.HarnessHerdr,
}

func base(p string) string { return path.Base(strings.TrimRight(p, "/")) }

// normalizedArgv re-splits a process title (e.g. "npm exec pkg") that node
// wrote into argv[0].
func normalizedArgv(p *proc.Process) []string {
	argv := p.Argv
	if len(argv) > 0 && strings.Contains(argv[0], " ") && interpreterRe.MatchString(base(p.Executable)) {
		return append(strings.Fields(argv[0]), argv[1:]...)
	}
	return argv
}

// program describes what an interpreter or launcher is actually running.
type program struct {
	identity    string   // script path, package, or module ("module:x")
	positionals []string // non-option arguments after the identity
	launcher    bool
}

var inlineFlags = map[string]bool{"-c": true, "-e": true, "--eval": true, "-p": true, "--print": true}

// valueFlags are interpreter options whose next token is a value, not a script.
var valueFlags = map[string]bool{
	"-r": true, "--require": true, "--import": true, "--loader": true, "--experimental-loader": true,
	"--env-file": true, "--inspect-port": true, "-C": true, "--conditions": true, "-W": true, "-X": true,
}

func scriptOf(argv []string) program {
	for i := 1; i < len(argv); i++ {
		a := argv[i]
		flagName, _, hasValue := strings.Cut(a, "=")
		switch {
		case inlineFlags[a] || (hasValue && inlineFlags[flagName]):
			return program{} // inline code: the remaining tokens are arguments, not a program
		case len(a) > 2 && a[0] == '-' && a[1] != '-' && (a[1] == 'c' || a[1] == 'e') && !hasValue:
			return program{} // bundled inline code, e.g. python -cCODE
		case a == "-m" && i+1 < len(argv):
			return program{identity: "module:" + argv[i+1], positionals: positionals(argv[i+2:])}
		case len(a) > 2 && strings.HasPrefix(a, "-m") && a[1] != '-':
			return program{identity: "module:" + a[2:], positionals: positionals(argv[i+1:])}
		case valueFlags[a]:
			i++ // skip the option's value
		case strings.HasPrefix(a, "-"):
			continue
		default:
			return program{identity: a, positionals: positionals(argv[i+1:])}
		}
	}
	return program{}
}

// positionals returns the subcommand immediately following a program identity,
// if any. Later tokens are never used: after an option they may be its value
// (e.g. "--format mcp"), and text alone must not establish identity.
func positionals(args []string) []string {
	if len(args) > 0 && args[0] != "" && !strings.HasPrefix(args[0], "-") {
		return args[:1]
	}
	return nil
}

// launcherProgram handles npx/bunx/uvx/pnpx, "npm exec", "pnpm dlx", "pipx run", "yarn dlx".
func launcherProgram(argv []string) (program, bool) {
	if len(argv) == 0 {
		return program{}, false
	}
	name := base(argv[0])
	start := -1
	switch name {
	case "npx", "bunx", "uvx", "pnpx":
		start = 1
	case "npm", "pnpm", "yarn", "pipx":
		if len(argv) > 1 && (argv[1] == "exec" || argv[1] == "x" || argv[1] == "dlx" || argv[1] == "run") {
			start = 2
		}
	}
	if start < 0 {
		return program{}, false
	}
	for i := start; i < len(argv); i++ {
		if !strings.HasPrefix(argv[i], "-") {
			return program{identity: argv[i], positionals: positionals(argv[i+1:]), launcher: true}, true
		}
	}
	return program{launcher: true}, true
}

func identityName(id string) string {
	n := base(versionRe.ReplaceAllString(id, ""))
	for _, ext := range []string{".js", ".mjs", ".cjs", ".ts", ".py"} {
		n = strings.TrimSuffix(n, ext)
	}
	return n
}

func hasFlag(argv []string, names ...string) bool {
	for _, a := range argv[min(1, len(argv)):] {
		for _, n := range names {
			if a == n || strings.HasPrefix(a, n+"=") {
				return true
			}
		}
	}
	return false
}

func rec(h taxonomy.Harness, r taxonomy.Role, rule string) Recognition {
	return Recognition{Harness: h, Role: r, Rule: rule}
}

// recognize derives harness and role from the process's own identity and
// marker keys. Ancestry inheritance happens in Classify.
func recognize(p *proc.Process, s *proc.Snapshot) Recognition {
	exe := p.Executable
	b := base(exe)
	lb := strings.ToLower(b)
	argv := normalizedArgv(p)

	if h, ok := multiplexers[lb]; ok {
		return rec(h, taxonomy.RoleMultiplexer, "exe:"+lb)
	}
	if h, ok := runtimes[lb]; ok {
		return rec(h, taxonomy.RoleRuntime, "exe:"+lb)
	}
	if terminals[lb] {
		return rec(taxonomy.HarnessTerminal, taxonomy.RoleTerminal, "exe:"+lb)
	}
	for prefix, h := range serviceHarness {
		if strings.HasPrefix(p.ServiceLabel, prefix) {
			// Only the harness runtime itself is the gateway; other jobs under the
			// harness's label namespace (tunnels, daemons) are helpers.
			if interpreterRe.MatchString(lb) || lb == "osascript" || lb == strings.TrimSuffix(strings.TrimPrefix(prefix, "ai."), ".") {
				return rec(h, taxonomy.RoleGateway, "service:"+strings.TrimSuffix(prefix, "."))
			}
			return rec(h, taxonomy.RoleHelper, "service:"+strings.TrimSuffix(prefix, "."))
		}
	}
	switch b {
	case "claude":
		return rec(taxonomy.HarnessClaude, taxonomy.RoleSession, "exe:claude")
	case "codex":
		if len(argv) > 1 && argv[1] == "mcp-server" {
			return rec(taxonomy.HarnessCodex, taxonomy.RoleMCPServer, "exe:codex mcp-server")
		}
		return rec(taxonomy.HarnessCodex, taxonomy.RoleSession, "exe:codex")
	case "hermes":
		return rec(taxonomy.HarnessHermes, taxonomy.RoleSession, "exe:hermes")
	case "openclaw":
		return rec(taxonomy.HarnessOpenClaw, taxonomy.RoleSession, "exe:openclaw")
	case "esbuild":
		if hasFlag(argv, "--service", "--serve") {
			return rec(taxonomy.HarnessDevServer, taxonomy.RoleDevServer, "exe:esbuild")
		}
	}
	if r, ok := recognizeBrowser(exe, argv); ok {
		return r
	}
	if !interpreterRe.MatchString(lb) && mcpTokenRe.MatchString(b) {
		return rec(markerHarness(p, taxonomy.HarnessMCP), taxonomy.RoleMCPServer, "exe:mcp")
	}

	var prog program
	if lp, ok := launcherProgram(argv); ok {
		prog = lp
	} else if lp, ok := launcherProgram(argvFrom(argv, 1)); ok && interpreterRe.MatchString(lb) {
		prog = lp // node /path/to/npx pkg
	} else if interpreterRe.MatchString(lb) {
		prog = scriptOf(argv)
		if lp2, ok := launcherProgram(argvFrom(argv, indexOf(argv, prog.identity))); ok && prog.identity != "" {
			prog = lp2
		}
	} else if len(argv) > 1 && (argv[1] == "mcp" || argv[1] == "mcp-server") {
		return rec(taxonomy.HarnessMCP, taxonomy.RoleMCPServer, "subcommand:mcp")
	}
	if prog.identity != "" {
		if r, ok := recognizeProgram(p, prog); ok {
			return r
		}
	}
	for _, m := range envMarkers {
		if p.HasEnvKey(m.key) {
			return rec(m.harness, m.role, "env:"+m.key)
		}
	}
	return none
}

// markerHarness returns the harness named by the first marker key, or def.
func markerHarness(p *proc.Process, def taxonomy.Harness) taxonomy.Harness {
	for _, m := range envMarkers {
		if p.HasEnvKey(m.key) {
			return m.harness
		}
	}
	return def
}

func argvFrom(argv []string, i int) []string {
	if i < 0 || i >= len(argv) {
		return nil
	}
	return argv[i:]
}

func indexOf(argv []string, s string) int {
	for i, a := range argv {
		if a == s {
			return i
		}
	}
	return -1
}

func recognizeProgram(p *proc.Process, prog program) (Recognition, bool) {
	id := prog.identity
	if mod, ok := strings.CutPrefix(id, "module:"); ok {
		if serves(mod, prog.positionals) {
			return rec(taxonomy.HarnessDevServer, taxonomy.RoleDevServer, "module:"+mod), true
		}
		if mcpTokenRe.MatchString(mod) {
			return rec(taxonomy.HarnessMCP, taxonomy.RoleMCPServer, "module:"+mod), true
		}
		return Recognition{}, false
	}
	switch {
	case strings.Contains(id, "/@anthropic-ai/claude-code/") || id == "@anthropic-ai/claude-code":
		return rec(taxonomy.HarnessClaude, taxonomy.RoleSession, "script:claude-code"), true
	case strings.Contains(id, "/@openai/codex/") || id == "@openai/codex":
		return rec(taxonomy.HarnessCodex, taxonomy.RoleSession, "script:codex"), true
	case strings.Contains(id, "/openclaw/") || strings.HasPrefix(identityName(id), "openclaw"):
		if len(prog.positionals) > 0 && prog.positionals[0] == "gateway" {
			return rec(taxonomy.HarnessOpenClaw, taxonomy.RoleGateway, "script:openclaw gateway"), true
		}
		return rec(taxonomy.HarnessOpenClaw, taxonomy.RoleSession, "script:openclaw"), true
	case identityName(id) == "hermes":
		return rec(taxonomy.HarnessHermes, taxonomy.RoleSession, "script:hermes"), true
	}
	name := identityName(id)
	if mcpTokenRe.MatchString(id) || (len(prog.positionals) > 0 && prog.positionals[0] == "mcp") {
		return rec(markerHarness(p, taxonomy.HarnessMCP), taxonomy.RoleMCPServer, "program:mcp"), true
	}
	if serves(name, prog.positionals) {
		return rec(taxonomy.HarnessDevServer, taxonomy.RoleDevServer, "program:"+name), true
	}
	return Recognition{}, false
}

var browserNames = map[string]bool{
	"google chrome": true, "google chrome for testing": true, "chromium": true, "chrome": true,
	"chrome-headless-shell": true, "headless_shell": true, "microsoft edge": true, "brave browser": true,
}

func recognizeBrowser(exe string, argv []string) (Recognition, bool) {
	lb := strings.ToLower(base(exe))
	isHelper := strings.Contains(lb, " helper")
	root := browserNames[lb]
	if !root && !isHelper {
		return Recognition{}, false
	}
	lexe := strings.ToLower(exe)
	automationPath := strings.Contains(lexe, "ms-playwright") || strings.Contains(lexe, "puppeteer") ||
		strings.Contains(lexe, "chrome-headless-shell") || strings.Contains(lexe, "for testing")
	automationFlag := hasFlag(argv, "--headless", "--remote-debugging-port", "--remote-debugging-pipe", "--enable-automation")
	if root && (automationPath || automationFlag) {
		return rec(taxonomy.HarnessBrowser, taxonomy.RoleBrowser, "browser:automation"), true
	}
	if isHelper && automationPath {
		// An automation build's helper is identifiable on its own, so it stays
		// visible even after its browser root has exited.
		return rec(taxonomy.HarnessBrowser, taxonomy.RoleBrowser, "browser:automation-helper"), true
	}
	return Recognition{}, false // helpers inherit from their browser; user browsers are not agents
}
