// Package taxonomy defines the stable vocabularies shared by classification,
// policy and output: harnesses, roles, verdicts and protection classes.
package taxonomy

// Harness identifies the agent tool or infrastructure a process belongs to.
type Harness string

// Harnesses.
const (
	HarnessNone      Harness = "none"
	HarnessClaude    Harness = "claude-code"
	HarnessCodex     Harness = "codex"
	HarnessOpenClaw  Harness = "openclaw"
	HarnessHermes    Harness = "hermes"
	HarnessHerdr     Harness = "herdr"
	HarnessTmux      Harness = "tmux"
	HarnessScreen    Harness = "screen"
	HarnessZellij    Harness = "zellij"
	HarnessMCP       Harness = "mcp"
	HarnessBrowser   Harness = "browser"
	HarnessDevServer Harness = "dev-server"
	HarnessContainer Harness = "container-runtime"
	HarnessVM        Harness = "vm-runtime"
	HarnessTerminal  Harness = "terminal"
)

// AllHarnesses lists every valid harness name.
var AllHarnesses = []Harness{HarnessNone, HarnessClaude, HarnessCodex, HarnessOpenClaw, HarnessHermes,
	HarnessHerdr, HarnessTmux, HarnessScreen, HarnessZellij, HarnessMCP, HarnessBrowser, HarnessDevServer,
	HarnessContainer, HarnessVM, HarnessTerminal}

// AgentHarness reports whether processes of this harness are agents whose
// children inherit agent relatedness.
func AgentHarness(h Harness) bool {
	switch h {
	case HarnessClaude, HarnessCodex, HarnessOpenClaw, HarnessHermes:
		return true
	}
	return false
}

// Role is a process's function within its harness.
type Role string

// Roles.
const (
	RoleNone        Role = "none"
	RoleGateway     Role = "gateway"
	RoleSession     Role = "session"
	RoleSubprocess  Role = "subprocess"
	RoleHelper      Role = "helper"
	RoleMCPServer   Role = "mcp-server"
	RoleBrowser     Role = "browser"
	RoleDevServer   Role = "dev-server"
	RoleRuntime     Role = "runtime"
	RoleMultiplexer Role = "multiplexer"
	RoleTerminal    Role = "terminal"
)

// AllRoles lists every valid role name.
var AllRoles = []Role{RoleNone, RoleGateway, RoleSession, RoleSubprocess, RoleHelper, RoleMCPServer,
	RoleBrowser, RoleDevServer, RoleRuntime, RoleMultiplexer, RoleTerminal}

// WorkerRole reports whether a role may ever be an orphan candidate (spec FR-009).
func WorkerRole(r Role) bool {
	switch r {
	case RoleSubprocess, RoleHelper, RoleMCPServer, RoleBrowser, RoleDevServer:
		return true
	}
	return false
}

// Verdict values (spec FR-008).
const (
	VerdictProtected       = "protected"
	VerdictInUse           = "in-use"
	VerdictOrphanCandidate = "orphan-candidate"
	VerdictUnknown         = "unknown"
	VerdictNotAgent        = "not-agent"
)

// AllVerdicts in display order.
var AllVerdicts = []string{VerdictProtected, VerdictInUse, VerdictOrphanCandidate, VerdictUnknown, VerdictNotAgent}

// Built-in protection classes (spec FR-012, data-model.md Policy).
const (
	ClassSelf              = "self"
	ClassOtherUser         = "other-user"
	ClassService           = "service"
	ClassGateway           = "gateway"
	ClassHarnessSupervised = "harness-supervised"
	ClassMultiplexer       = "multiplexer"
	ClassRuntime           = "runtime"
	ClassTerminal          = "terminal"
	ClassLiveParentMCP     = "live-parent-mcp"
	ClassHarnessBrowser    = "harness-browser"
	ClassLiveSessionChild  = "live-session-child"
	ClassOperatorRule      = "operator-rule"
)

// BuiltinClasses lists the built-in classes that policy overrides may name.
var BuiltinClasses = []string{ClassSelf, ClassOtherUser, ClassService, ClassGateway, ClassHarnessSupervised,
	ClassMultiplexer, ClassRuntime, ClassTerminal, ClassLiveParentMCP, ClassHarnessBrowser,
	ClassLiveSessionChild}

// NonOverridable classes can never be removed by policy.
var NonOverridable = map[string]bool{ClassSelf: true, ClassOtherUser: true}
