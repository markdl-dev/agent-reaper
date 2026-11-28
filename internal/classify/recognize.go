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
	// FromTitle is set when the harness/role came only from a rewritten
	// process title (argv[0] not naming the executable), which the process
	// controls; such identity never supports orphan candidacy (FR-007).
	FromTitle bool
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
	{"CODEX_MANAGED_BY_NPM", taxonomy.HarnessCodex, taxonomy.RoleSubprocess},
	{"OPENCLAW_SERVICE_MARKER", taxonomy.HarnessOpenClaw, taxonomy.RoleHelper},
	{"HERMES_SPAWN", taxonomy.HarnessHermes, taxonomy.RoleHelper},
	{"HERMES_SUPERVISED_CHILD", taxonomy.HarnessHermes, taxonomy.RoleHelper},
	{"HERMES_SESSION_ID", taxonomy.HarnessHermes, taxonomy.RoleSubprocess},
	{"OPENCLAW_LAUNCHD_LABEL", taxonomy.HarnessOpenClaw, taxonomy.RoleHelper},
	// Pane markers (fallback only, listed after agent markers): every process
	// started in a pane inherits them, including agent workers, so they never
	// override agent recognition; they only cover otherwise-unrecognised
	// processes. HERMES_HOME is deliberately not a marker: shell profiles
	// commonly export it, so it does not identify Hermes-spawned work.
	{"HERDR_ENV", taxonomy.HarnessHerdr, taxonomy.RoleMultiplexer},
	{"TMUX", taxonomy.HarnessTmux, taxonomy.RoleMultiplexer},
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
type devServer struct {
	allow, deny map[string]bool
	opts        *argSpec // global options that may precede the subcommand
}

func set(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

var devServers = map[string]devServer{
	"vite":               {deny: set("build", "optimize"), opts: &viteSpec},
	"parcel":             {deny: set("build"), opts: &parcelSpec},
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
	"flask":              {allow: set("run"), opts: &flaskSpec},
	"http.server":        {},
	"rails":              {allow: set("server", "s")},
}

var viteSpec = argSpec{
	value:   set("--config", "-c", "--mode", "-m", "--base", "--logLevel", "-l", "--filter", "-f", "--host", "--port", "--outDir"),
	boolean: set("--debug", "-d", "--clearScreen", "--force", "--open", "--strictPort", "--cors"),
}

var parcelSpec = argSpec{
	value:   set("--dist-dir", "--public-url", "--port", "-p", "--host", "--cache-dir", "--config"),
	boolean: set("--no-cache", "--no-hmr", "--https", "--open"),
}

var flaskSpec = argSpec{value: set("--app", "-A", "--env-file", "-e"), boolean: set("--debug", "--no-debug")}

// serves reports whether the program runs a server, using its subcommand
// (found after any modelled global options; unmodelled options fail closed).
func serves(name string, prog program) bool {
	d, ok := devServers[name]
	if !ok {
		return false
	}
	sub := ""
	if len(prog.positionals) > 0 {
		sub = prog.positionals[0]
	} else if len(prog.rest) > 0 && strings.HasPrefix(prog.rest[0], "-") {
		if d.opts == nil {
			return d.allow == nil && d.deny == nil // options of an unmodelled tool: only always-server tools
		}
		s, _, ok := firstProgram(prog.rest, *d.opts)
		switch {
		case ok:
			sub = s
		case firstProgramEnd(prog.rest, *d.opts):
			sub = "" // only options, no subcommand
		default:
			return false // unmodelled option: fail closed (not a server)
		}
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
func normalizedArgv(p *proc.Process) (argv []string, titled bool) {
	argv = []string(p.IdentityArgv)
	if len(argv) == 0 {
		argv = p.Argv
	}
	// A real argv[0] can contain spaces when the executable path does; only a
	// rewritten title (not the executable path or name) is re-split.
	isExe := len(argv) > 0 && (argv[0] == p.Executable || base(argv[0]) == base(p.Executable))
	if len(argv) > 0 && !isExe && strings.Contains(argv[0], " ") && interpreterRe.MatchString(base(p.Executable)) {
		return append(strings.Fields(argv[0]), argv[1:]...), true
	}
	return argv, false
}

// recognize derives harness and role from the process's own identity and
// marker keys; identity that depends on a rewritten title is flagged.
func recognize(p *proc.Process, s *proc.Snapshot) Recognition {
	argv, titled := normalizedArgv(p)
	r := recognizeArgv(p, s, argv)
	if titled {
		// Recompute without the title: if the outcome differs, the title alone
		// established it.
		plain := append([]string{p.Executable}, argv[min(len(argv), len(strings.Fields(firstArg(p)))):]...)
		if r0 := recognizeArgv(p, s, plain); r0.Harness != r.Harness || r0.Role != r.Role {
			r.FromTitle = true
		}
	}
	return r
}

func firstArg(p *proc.Process) string {
	argv := []string(p.IdentityArgv)
	if len(argv) == 0 {
		argv = p.Argv
	}
	if len(argv) == 0 {
		return ""
	}
	return argv[0]
}

// program describes what an interpreter or launcher is actually running.
type program struct {
	identity    string   // script path, package, or module ("module:x")
	positionals []string // the subcommand immediately after the identity, if any
	rest        []string // every token after the identity
	launcher    bool
}

// argSpec models an interpreter's or launcher's options well enough to find
// the program it runs. Anything not modelled fails closed: an unknown option
// means no program identity is derived (spec FR-007).
type argSpec struct {
	value   map[string]bool // options whose next token is their operand
	boolean map[string]bool // options without an operand
	inline  map[string]bool // options introducing inline code: no program
	// anyLong treats unlisted "--long" options as boolean. It is a fail-open
	// default and no spec in this package enables it.
	anyLong bool
	// eqOnly lists options accepted only in "--name=value" form.
	eqOnly map[string]bool
	// short handles clustered short options (python, ruby, perl); it returns
	// (skipNext, inline, ok).
	short func(flag string) (bool, bool, bool)
}

func names(xs ...string) map[string]bool { return set(xs...) }

var (
	// Node options are enumerated; an unlisted option (with or without "=")
	// fails closed so no operand can be mistaken for the script.
	nodeSpec = argSpec{
		value: names("-r", "--require", "--import", "--loader", "--experimental-loader", "--env-file",
			"--inspect-port", "-C", "--conditions", "--title", "--input-type", "--redirect-warnings",
			"--diagnostic-dir", "--report-dir", "--report-directory", "--report-filename", "--icu-data-dir",
			"--openssl-config", "--cpu-prof-dir", "--cpu-prof-name", "--heap-prof-dir", "--heap-prof-name",
			"--watch-path", "--test-reporter", "--test-reporter-destination", "--experimental-policy"),
		boolean: names("-i", "-v", "-h", "-c", "--inspect", "--inspect-brk", "--inspect-wait", "--no-warnings",
			"--enable-source-maps", "--experimental-vm-modules", "--expose-gc", "--trace-warnings",
			"--no-deprecation", "--preserve-symlinks", "--preserve-symlinks-main", "--abort-on-uncaught-exception",
			"--watch", "--test", "--trace-uncaught", "--pending-deprecation", "--throw-deprecation",
			"--frozen-intrinsics", "--experimental-strip-types", "--no-addons", "--jitless", "--prof",
			"--cpu-prof", "--heap-prof", "--trace-deprecation", "--trace-exit", "--trace-sigint",
			"--no-experimental-fetch", "--experimental-wasm-modules", "--experimental-json-modules",
			"--experimental-modules", "--insecure-http-parser", "--use-strict", "--no-global-search-paths"),
		inline: names("-e", "--eval", "-p", "--print"),
		// Options written "--name=value" are accepted only for these names.
		eqOnly: names("--max-old-space-size", "--max-semi-space-size", "--stack-size", "--stack-trace-limit",
			"--unhandled-rejections", "--experimental-default-type", "--dns-result-order", "--secure-heap",
			"--max-http-header-size", "--tls-min-v1.2", "--tls-max-v1.3", "--experimental-specifier-resolution",
			"--inspect", "--inspect-brk", "--inspect-wait"),
	}
	pythonSpec = argSpec{
		value:   names("--check-hash-based-pycs"),
		boolean: names("--version", "--help"),
		short:   clusterShort("bBdEhiIOPqRsSuvVx", "WX", "c", "m"),
	}
	rubySpec = argSpec{
		boolean: names("--verbose", "--version", "--jit", "--yjit", "--help"),
		inline:  names("-e"),
		short:   clusterShort("acdlnpsSvwyW0", "ICEFrxK", "e", ""),
	}
	perlSpec = argSpec{
		inline: names("-e", "-E"),
		short:  clusterShort("acnpslwtTUWX", "IMmx", "eE", ""),
	}
	npmExecSpec = argSpec{
		value: names("--package", "-p", "--cache", "--userconfig", "--registry", "--prefix", "--workspace", "-w"),
		boolean: names("-y", "--yes", "--no", "-q", "--quiet", "--silent", "--prefer-offline", "--prefer-online",
			"--offline", "--ignore-existing", "--include-workspace-root", "--workspaces", "-ws"),
		inline: names("--call", "-c"),
	}
	pnpmDlxSpec = argSpec{value: names("--package"), boolean: names("--silent"), inline: names("-c", "--shell-mode")}
	yarnDlxSpec = argSpec{value: names("-p", "--package"), boolean: names("-q", "--quiet")}
	bunxSpec    = argSpec{value: names("-p", "--package"), boolean: names("--bun")}
	uvxSpec     = argSpec{
		value: names("--from", "--with", "--with-requirements", "--with-editable", "--python", "-p",
			"--index-url", "--extra-index-url", "--index"),
		boolean: names("-q", "--quiet", "-v", "--verbose", "--offline", "--refresh", "--isolated", "-n", "--no-cache"),
	}
	pipxRunSpec = argSpec{value: names("--spec", "--python", "--pip-args"), boolean: names("--no-cache", "-q", "--quiet", "-v", "--verbose")}
)

// clusterShort builds a parser for clustered short options such as "-uB",
// "-Ilib" or "-W ignore". boolean letters stand alone; value letters take the
// rest of the token or the next token; inline letters mean inline code; module
// letters (python -m) are handled by the caller and rejected here.
func clusterShort(boolean, value, inline, module string) func(string) (bool, bool, bool) {
	return func(flag string) (bool, bool, bool) {
		letters := flag[1:]
		for k := 0; k < len(letters); k++ {
			ch := letters[k : k+1]
			switch {
			case strings.Contains(inline, ch):
				return false, true, true
			case module != "" && strings.Contains(module, ch):
				return false, false, false // module handled before reaching here
			case strings.Contains(value, ch):
				return k == len(letters)-1, false, true // operand attached, or the next token
			case strings.Contains(boolean, ch):
				continue
			default:
				return false, false, false
			}
		}
		return false, false, true
	}
}

// firstProgram returns the program token and the tokens after it, or ok=false
// when the command line cannot be modelled (unknown option, inline code).
func firstProgram(args []string, spec argSpec) (string, []string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1], args[i+2:], true
			}
			return "", nil, false
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a, args[i+1:], true
		}
		flag, _, hasValue := strings.Cut(a, "=")
		switch {
		case spec.inline[flag]:
			return "", nil, false
		case hasValue && (spec.value[flag] || spec.eqOnly[flag] || (spec.anyLong && strings.HasPrefix(flag, "--"))):
			continue // operand attached with "="
		case spec.value[a]:
			i++
		case spec.boolean[a]:
		case spec.anyLong && strings.HasPrefix(a, "--"):
		case spec.short != nil && !strings.HasPrefix(a, "--"):
			skip, inline, ok := spec.short(a)
			if inline || !ok {
				return "", nil, false
			}
			if skip {
				i++
			}
		default:
			return "", nil, false
		}
	}
	return "", nil, false
}

// firstProgramEnd reports whether args consist solely of modelled options.
func firstProgramEnd(args []string, spec argSpec) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "--" {
			return false
		}
		flag, _, hasValue := strings.Cut(a, "=")
		switch {
		case hasValue && (spec.value[flag] || spec.eqOnly[flag]):
		case spec.value[a]:
			i++
			if i >= len(args) {
				return false
			}
		case spec.boolean[a]:
		default:
			return false
		}
	}
	return true
}

func interpreterSpec(lb string) (argSpec, bool) {
	switch {
	case lb == "node" || lb == "nodejs" || lb == "bun" || lb == "deno":
		return nodeSpec, true
	case strings.HasPrefix(lb, "python"):
		return pythonSpec, true
	case lb == "ruby":
		return rubySpec, true
	case lb == "perl":
		return perlSpec, true
	}
	return argSpec{}, false
}

// pythonModule finds "-m mod" / "-mmod" after modelled options.
func pythonModule(args []string) (string, []string, bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-m" && i+1 < len(args):
			return args[i+1], args[i+2:], true
		case len(a) > 2 && strings.HasPrefix(a, "-m") && a[1] != '-':
			return a[2:], args[i+1:], true
		case !strings.HasPrefix(a, "-") || a == "--":
			return "", nil, false
		case pythonSpec.value[a]:
			i++
		default:
			skip, inline, ok := pythonSpec.short(a)
			if inline || !ok {
				return "", nil, false
			}
			if skip {
				i++
			}
		}
	}
	return "", nil, false
}

func scriptOf(lb string, argv []string) program {
	if len(argv) < 2 {
		return program{}
	}
	args := argv[1:]
	if strings.HasPrefix(lb, "python") {
		if mod, rest, ok := pythonModule(args); ok {
			return program{identity: "module:" + mod, positionals: positionals(rest), rest: rest}
		}
	}
	spec, ok := interpreterSpec(lb)
	if !ok {
		return program{}
	}
	id, rest, ok := firstProgram(args, spec)
	if !ok {
		return program{}
	}
	if (lb == "deno" || lb == "bun") && id == "run" { // "deno run [opts] script"
		if id, rest, ok = firstProgram(rest, spec); !ok {
			return program{}
		}
	}
	return program{identity: id, positionals: positionals(rest), rest: rest}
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
	var spec argSpec
	start := -1
	switch {
	case name == "npx" || name == "pnpx":
		spec, start = npmExecSpec, 1
	case name == "bunx":
		spec, start = bunxSpec, 1
	case name == "uvx":
		spec, start = uvxSpec, 1
	case name == "npm" && len(argv) > 1 && (argv[1] == "exec" || argv[1] == "x"):
		spec, start = npmExecSpec, 2
	case name == "pnpm" && len(argv) > 1 && argv[1] == "dlx":
		spec, start = pnpmDlxSpec, 2
	case name == "yarn" && len(argv) > 1 && argv[1] == "dlx":
		spec, start = yarnDlxSpec, 2
	case name == "pipx" && len(argv) > 1 && argv[1] == "run":
		spec, start = pipxRunSpec, 2
	}
	if start < 0 {
		return program{}, false
	}
	id, rest, ok := firstProgram(argv[start:], spec)
	if !ok {
		return program{launcher: true}, true // recognised launcher, unknown program: no identity
	}
	return program{identity: id, positionals: positionals(rest), rest: rest, launcher: true}, true
}

// packageName strips a version from a package spec, keeping any scope:
// "@openai/codex@latest" -> "@openai/codex", "vite@5" -> "vite".
func packageName(id string) string {
	if strings.HasPrefix(id, "@") {
		if i := strings.Index(id[1:], "@"); i >= 0 {
			return id[:i+1]
		}
		return id
	}
	if i := strings.Index(id, "@"); i > 0 {
		return id[:i]
	}
	return id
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

// recognizeArgv derives harness and role from the executable, the given
// argument vector and marker keys. Ancestry inheritance happens in Classify.
func recognizeArgv(p *proc.Process, s *proc.Snapshot, argv []string) Recognition {
	exe := p.Executable
	b := base(exe)
	lb := strings.ToLower(b)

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
		if len(argv) > 1 && argv[1] == "gateway" {
			return rec(taxonomy.HarnessOpenClaw, taxonomy.RoleGateway, "exe:openclaw gateway")
		}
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
		prog = scriptOf(lb, argv)
		if lp2, ok := launcherProgram(argvFrom(argv, indexOf(argv, prog.identity))); ok && prog.identity != "" {
			prog = lp2
		}
	} else if sub, ok := mcpSubcommandExes[lb]; ok && len(argv) > 1 && argv[1] == sub {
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
		if serves(mod, prog) {
			return rec(taxonomy.HarnessDevServer, taxonomy.RoleDevServer, "module:"+mod), true
		}
		if mcpTokenRe.MatchString(mod) {
			return rec(taxonomy.HarnessMCP, taxonomy.RoleMCPServer, "module:mcp"), true // never echo the raw module name
		}
		return Recognition{}, false
	}
	switch {
	case strings.Contains(id, "/@anthropic-ai/claude-code/") || packageName(id) == "@anthropic-ai/claude-code":
		return rec(taxonomy.HarnessClaude, taxonomy.RoleSession, "script:claude-code"), true
	case strings.Contains(id, "/@openai/codex/") || packageName(id) == "@openai/codex":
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
	if mcpTokenRe.MatchString(id) { // the program identity itself names MCP; an "mcp" argument alone never does
		return rec(markerHarness(p, taxonomy.HarnessMCP), taxonomy.RoleMCPServer, "program:mcp"), true
	}
	if serves(name, prog) {
		return rec(taxonomy.HarnessDevServer, taxonomy.RoleDevServer, "program:"+name), true
	}
	return Recognition{}, false
}

// mcpSubcommandExes are native executables known to serve MCP via a fixed
// subcommand; an "mcp" argument to any other program is not evidence.
var mcpSubcommandExes = map[string]string{
	"cua-driver": "mcp",
}

var browserNames = map[string]bool{
	"google chrome": true, "google chrome for testing": true, "chromium": true, "chrome": true,
	"chrome-headless-shell": true, "headless_shell": true, "microsoft edge": true, "brave browser": true,
}

// managedProfile reports a harness-managed browser profile (OpenClaw keeps its
// managed Chrome profile under <state>/browser/<profile>/user-data).
func managedProfile(argv []string) bool {
	for i, a := range argv {
		dir := ""
		if v, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			dir = v
		} else if a == "--user-data-dir" && i+1 < len(argv) {
			dir = argv[i+1]
		}
		if dir != "" && strings.Contains(dir, "/.openclaw") && strings.Contains(dir, "/browser/") {
			return true
		}
	}
	return false
}

func recognizeBrowser(exe string, argv []string) (Recognition, bool) {
	lb := strings.ToLower(base(exe))
	isHelper := false
	for name := range browserNames {
		if strings.HasPrefix(lb, name+" helper") {
			isHelper = true // a helper of a known browser, e.g. "google chrome helper (renderer)"
			break
		}
	}
	root := browserNames[lb]
	if !root && !isHelper {
		return Recognition{}, false
	}
	lexe := strings.ToLower(exe)
	automationPath := strings.Contains(lexe, "ms-playwright") || strings.Contains(lexe, "puppeteer") ||
		strings.Contains(lexe, "chrome-headless-shell") || strings.Contains(lexe, "for testing")
	automationFlag := hasFlag(argv, "--headless", "--remote-debugging-port", "--remote-debugging-pipe", "--enable-automation") ||
		managedProfile(argv)
	if root && (automationPath || automationFlag) {
		return rec(taxonomy.HarnessBrowser, taxonomy.RoleBrowser, "browser:automation"), true
	}
	if isHelper && (automationPath || automationFlag) {
		// An automation build's helper is identifiable on its own, so it stays
		// visible even after its browser root has exited.
		return rec(taxonomy.HarnessBrowser, taxonomy.RoleBrowser, "browser:automation-helper"), true
	}
	return Recognition{}, false // helpers inherit from their browser; user browsers are not agents
}
