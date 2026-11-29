package classify

import (
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/redact"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Evidence effects.
const (
	Supports = "supports"
	Blocks   = "blocks"
)

// Lineage and activity values.
const (
	LineageAttached = "attached"
	LineageDetached = "detached"
	LineageUnknown  = "unknown"
	ActivityBusy    = "busy"
	ActivityIdle    = "idle"
	ActivityUnknown = "unknown"
)

// Evidence is one fact considered for a verdict (data-model.md Evidence).
type Evidence struct {
	Code   string `json:"code"`
	Fact   string `json:"fact"`
	Source string `json:"source"`
	Effect string `json:"effect"`
}

// Protection names what protects a process.
type Protection struct {
	Class  string `json:"class"`
	Rule   string `json:"rule,omitempty"`
	Source string `json:"source"`
}

// Item is a classified process.
type Item struct {
	Process *proc.Process
	Recognition
	AgentRelated bool
	Lineage      string
	Activity     string
	Verdict      string
	Reason       string
	Evidence     []Evidence
	Missing      []Evidence
	Protection   *Protection
	TreeRoot     int
}

// Result is a classified snapshot.
type Result struct {
	Snapshot *proc.Snapshot
	Policy   *policy.Policy
	Items    map[int]*Item
}

// supervisorKey scopes supervision to one user: a harness run by another
// account cannot supervise this user's processes.
type supervisorKey struct {
	harness taxonomy.Harness
	uid     int
}

// Options adjusts classification for cleanup planning.
type Options struct {
	// IgnoreActivity treats busy processes as if activity were not a
	// blocker; used only to find runaway pre-candidates (F02 FR-013). Unknown
	// activity still blocks.
	IgnoreActivity bool
}

type classifier struct {
	s           *proc.Snapshot
	pol         *policy.Policy
	opt         Options
	items       map[int]*Item
	selfSet     map[int]bool
	supervisors map[supervisorKey]int
}

// Classify assigns a verdict to every process in the snapshot.
func Classify(s *proc.Snapshot, pol *policy.Policy) *Result {
	return ClassifyWith(s, pol, Options{})
}

// ClassifyWith is Classify with options.
func ClassifyWith(s *proc.Snapshot, pol *policy.Policy, opt Options) *Result {
	if pol == nil {
		pol = policy.Default()
	}
	c := &classifier{s: s, pol: pol, opt: opt, items: map[int]*Item{}, selfSet: map[int]bool{s.SelfPID: true},
		supervisors: map[supervisorKey]int{}}
	for _, a := range s.Ancestors(s.SelfPID) {
		c.selfSet[a.PID] = true
	}
	for pid, p := range s.Processes {
		c.items[pid] = &Item{Process: p, Recognition: recognize(p, s)}
	}
	for _, it := range c.items {
		c.inherit(it)
		it.AgentRelated = it.Harness != taxonomy.HarnessNone // terminals included so their class applies
		it.Lineage = c.lineage(it.Process)
		it.Activity = c.activity(it.Process)
	}
	for _, it := range c.items {
		if !taxonomy.AgentHarness(it.Harness) || it.Inherited {
			continue
		}
		// Any live gateway or session (attached, detached or service-managed) is a
		// supervisor whose marked children must not be treated as orphans.
		if it.Process.State == proc.StateZombie {
			continue // an exited (zombie) harness supervises nothing; stopped ones may resume
		}
		if it.Role == taxonomy.RoleGateway || it.Role == taxonomy.RoleSession {
			c.supervisors[supervisorKey{it.Harness, it.Process.UID}] = it.Process.PID
		}
	}
	for _, it := range c.items {
		c.decide(it)
	}
	for _, it := range c.items {
		if it.Verdict == taxonomy.VerdictOrphanCandidate && it.TreeRoot == 0 {
			c.checkTree(it)
		}
	}
	return &Result{Snapshot: s, Policy: pol, Items: c.items}
}

func (c *classifier) inherit(it *Item) {
	if it.Harness != taxonomy.HarnessNone {
		return
	}
	for _, a := range c.s.Ancestors(it.Process.PID) {
		if a.PID == 1 {
			return
		}
		ar := recognize(a, c.s)
		if ar.Harness == taxonomy.HarnessNone {
			continue
		}
		var r Recognition
		switch {
		case taxonomy.AgentHarness(ar.Harness):
			r = Recognition{Harness: ar.Harness, Role: taxonomy.RoleSubprocess}
		case ar.Role == taxonomy.RoleBrowser:
			r = Recognition{Harness: taxonomy.HarnessBrowser, Role: taxonomy.RoleBrowser}
		case ar.Role == taxonomy.RoleMCPServer, ar.Role == taxonomy.RoleDevServer:
			r = Recognition{Harness: ar.Harness, Role: taxonomy.RoleHelper}
		case ar.Role == taxonomy.RoleRuntime:
			r = Recognition{Harness: ar.Harness, Role: taxonomy.RoleRuntime}
		case ar.Role == taxonomy.RoleMultiplexer && a.PID == it.Process.PPID:
			// A multiplexer's direct children are its sessions (protected);
			// deeper descendants are not made agents by the multiplexer.
			r = Recognition{Harness: ar.Harness, Role: taxonomy.RoleMultiplexer}
		default:
			return
		}
		r.Rule = fmt.Sprintf("ancestor:%d:%s", a.PID, ar.Rule)
		r.Inherited = true
		it.Recognition = r
		return
	}
}

func (c *classifier) lineage(p *proc.Process) string {
	if p.PPID == 1 || c.s.SubreaperPIDs[p.PPID] {
		return LineageDetached
	}
	if p.PPID == 0 || c.s.Processes[p.PPID] == nil {
		return LineageUnknown
	}
	return LineageAttached
}

func (c *classifier) activity(p *proc.Process) string {
	if p.CPUPercent == nil {
		return ActivityUnknown
	}
	if *p.CPUPercent > c.pol.IdleCPUPercent {
		return ActivityBusy
	}
	return ActivityIdle
}

func (it *Item) add(code, fact, source, effect string) {
	it.Evidence = append(it.Evidence, Evidence{Code: code, Fact: fact, Source: source, Effect: effect})
}

func (it *Item) miss(code, fact, source string) {
	it.Missing = append(it.Missing, Evidence{Code: code, Fact: fact, Source: source, Effect: Blocks})
}

func (it *Item) set(verdict, reason string) {
	it.Verdict, it.Reason = verdict, reason
}

func (it *Item) protect(class, rule, source, reason string) {
	it.Protection = &Protection{Class: class, Rule: rule, Source: source}
	it.add("protected-class", reason, source, Blocks)
	it.set(taxonomy.VerdictProtected, reason)
}

// name is a process's executable basename, redacted for use in reasons.
func name(p *proc.Process) string { return nameRedactor.String(path.Base(p.Executable)) }

var nameRedactor = redact.New("")

func (c *classifier) ruleMatch(it *Item) *policy.Rule {
	p := it.Process
	for i := range c.pol.Protect {
		r := &c.pol.Protect[i]
		if r.Executable != "" {
			if strings.Contains(r.Executable, "/") {
				if p.Executable != r.Executable {
					continue
				}
			} else if path.Base(p.Executable) != r.Executable {
				continue
			}
		}
		if r.ServiceLabel != "" && p.ServiceLabel != r.ServiceLabel {
			continue
		}
		if r.Harness != "" && string(it.Harness) != r.Harness {
			continue
		}
		if r.Role != "" && string(it.Role) != r.Role {
			continue
		}
		return r
	}
	return nil
}

// ownProtection returns the class that protects the process itself, if any.
func (c *classifier) ownProtection(it *Item) (class, rule, reason string) {
	p := it.Process
	active := c.pol.ClassActive
	switch {
	case p.ServiceLabel != "" && active(taxonomy.ClassService):
		return taxonomy.ClassService, "", "managed by the service manager as " + nameRedactor.String(p.ServiceLabel)
	case it.Role == taxonomy.RoleGateway && active(taxonomy.ClassGateway):
		return taxonomy.ClassGateway, "", "agent gateway (" + string(it.Harness) + ")"
	case it.Role == taxonomy.RoleMultiplexer && active(taxonomy.ClassMultiplexer):
		return taxonomy.ClassMultiplexer, "", "terminal multiplexer (" + string(it.Harness) + ")"
	case it.Role == taxonomy.RoleRuntime && active(taxonomy.ClassRuntime):
		return taxonomy.ClassRuntime, "", "container/VM runtime (" + string(it.Harness) + ")"
	case it.Role == taxonomy.RoleTerminal && active(taxonomy.ClassTerminal):
		return taxonomy.ClassTerminal, "", "terminal application"
	}
	if r := c.ruleMatch(it); r != nil {
		return taxonomy.ClassOperatorRule, r.Name, "operator protection rule " + r.Name + ": " + r.Reason
	}
	if it.Role == taxonomy.RoleBrowser && it.Lineage == LineageAttached && active(taxonomy.ClassHarnessBrowser) {
		for _, a := range c.s.Ancestors(p.PID) {
			if ai := c.items[a.PID]; ai != nil && taxonomy.AgentHarness(ai.Harness) {
				return taxonomy.ClassHarnessBrowser, "", fmt.Sprintf("automation browser managed by live %s process %d", ai.Harness, a.PID)
			}
		}
	}
	if it.Lineage == LineageAttached {
		sess := c.liveSessionAncestor(p.PID)
		switch {
		case sess == nil:
		case it.Role == taxonomy.RoleMCPServer && active(taxonomy.ClassLiveParentMCP):
			return taxonomy.ClassLiveParentMCP, "", fmt.Sprintf("MCP server under live %s %s %d", sess.Harness, sess.Role, sess.Process.PID)
		case (it.Role == taxonomy.RoleSubprocess || it.Role == taxonomy.RoleHelper) && active(taxonomy.ClassLiveSessionChild):
			return taxonomy.ClassLiveSessionChild, "", fmt.Sprintf("%s %s under live %s %s %d", it.Harness, it.Role, sess.Harness, sess.Role, sess.Process.PID)
		}
	}
	return "", "", ""
}

// supervisedBy returns the harness and marker key when the process carries a
// supervised-child marker of a harness whose same-user supervisor is running.
func (c *classifier) supervisedBy(it *Item) (taxonomy.Harness, string) {
	if !c.pol.ClassActive(taxonomy.ClassHarnessSupervised) {
		return "", ""
	}
	for _, k := range it.Process.EnvKeys {
		if h, ok := SupervisedChildMarkers[k]; ok {
			if _, running := c.supervisors[supervisorKey{h, it.Process.UID}]; running {
				return h, k
			}
		}
	}
	return "", ""
}

// liveSessionAncestor returns the nearest live agent session or gateway above
// pid, or nil. Orphaned workers (detached roots) are not sessions, so members of
// an orphan tree never count as having a live session.
func (c *classifier) liveSessionAncestor(pid int) *Item {
	for _, a := range c.s.Ancestors(pid) {
		if a.PID == 1 {
			return nil
		}
		ai := c.items[a.PID]
		if ai != nil && taxonomy.AgentHarness(ai.Harness) && (ai.Role == taxonomy.RoleSession || ai.Role == taxonomy.RoleGateway) {
			return ai
		}
	}
	return nil
}

func (c *classifier) decide(it *Item) {
	p := it.Process
	if it.Rule != "" {
		it.add("recognised", fmt.Sprintf("%s/%s via %s", it.Harness, it.Role, it.Rule), "recognition", Supports)
	}
	if c.selfSet[p.PID] {
		it.Protection = &Protection{Class: taxonomy.ClassSelf, Source: "process-table"}
		it.set(taxonomy.VerdictProtected, "agent-reaper itself or one of its ancestors")
		return
	}
	if p.UID != c.s.CurrentUID {
		// Before the not-agent decision: another user's process (often with
		// unreadable details) cannot be shown not to be an agent.
		it.Protection = &Protection{Class: taxonomy.ClassOtherUser, Source: "process-table"}
		if !p.DetailsReadable {
			it.miss("details", p.ReadError, "procargs")
		}
		it.set(taxonomy.VerdictProtected, "owned by another user")
		return
	}
	if !it.AgentRelated {
		// Explicit operator rules protect even processes built-in recognition
		// does not know (e.g. a custom agent daemon); such processes are then
		// reported as agent-related so the protection is visible.
		if r := c.ruleMatch(it); r != nil {
			it.AgentRelated = true
			it.protect(taxonomy.ClassOperatorRule, r.Name, c.pol.Source, "operator protection rule "+r.Name+": "+r.Reason)
			return
		}
		if !p.DetailsReadable {
			// Without argv/environment, agent relatedness cannot be ruled out.
			it.miss("details", "process details unreadable: "+p.ReadError, "procargs")
			it.set(taxonomy.VerdictUnknown, "process details unreadable; agent relatedness cannot be established")
			return
		}
		it.set(taxonomy.VerdictNotAgent, "not recognised as agent-related")
		return
	}
	if class, rule, reason := c.ownProtection(it); class != "" {
		src := "built-in"
		if class == taxonomy.ClassOperatorRule {
			src = c.pol.Source
		}
		it.protect(class, rule, src, reason)
		return
	}
	for _, a := range c.s.Ancestors(p.PID) {
		if a.PID == 1 {
			break
		}
		ai := c.items[a.PID]
		if ai == nil {
			continue
		}
		if ai.Role == taxonomy.RoleGateway && c.pol.ClassActive(taxonomy.ClassGateway) {
			// Checked by role so a service label on the gateway cannot shadow it.
			it.protect(taxonomy.ClassGateway, "", "ancestry", fmt.Sprintf("descendant of live gateway %d (%s)", a.PID, name(a)))
			return
		}
		if class, rule, reason := c.ownProtection(ai); class == taxonomy.ClassGateway || class == taxonomy.ClassRuntime || class == taxonomy.ClassOperatorRule || class == taxonomy.ClassMultiplexer {
			src := "ancestry"
			if class == taxonomy.ClassOperatorRule {
				src = c.pol.Source // the rule is defined in the policy file
			}
			it.protect(class, rule, src, fmt.Sprintf("descendant of live %d (%s): %s", a.PID, name(a), reason))
			it.add("ancestry", fmt.Sprintf("protection inherited from live ancestor %d (%s)", a.PID, name(a)), "ancestry", Blocks)
			return
		}
	}
	if it.Lineage == LineageDetached {
		if h, k := c.supervisedBy(it); h != "" {
			it.protect(taxonomy.ClassHarnessSupervised, "", "env-keys",
				fmt.Sprintf("supervised child (%s) while %s supervisor %d is running", k, h, c.supervisors[supervisorKey{h, p.UID}]))
			return
		}
	}
	switch it.Lineage {
	case LineageAttached:
		parent := c.s.Processes[p.PPID]
		it.add("attached", fmt.Sprintf("parent %d (%s) is alive", parent.PID, name(parent)), "process-table", Blocks)
		it.set(taxonomy.VerdictInUse, "attached to a live parent")
		return
	case LineageUnknown:
		it.miss("lineage", "parent process is not observable", "process-table")
		it.set(taxonomy.VerdictUnknown, "parent process is not observable")
		return
	}
	it.add("detached", "launching parent exited; reparented to init", "process-table", Supports)
	if it.FromTitle {
		it.miss("identity", "role derived only from a rewritten process title (process-controlled)", "recognition")
		it.set(taxonomy.VerdictUnknown, "identity derived only from a rewritten process title")
		return
	}
	if !taxonomy.WorkerRole(it.Role) {
		it.set(taxonomy.VerdictUnknown, fmt.Sprintf("detached %s (%s); abandonment cannot be established", it.Role, it.Harness))
		return
	}
	if !p.DetailsReadable {
		it.miss("details", "process details unreadable: "+p.ReadError, "procargs")
	} else {
		it.add("details", "process details fully read", "procargs", Supports)
	}
	switch {
	case !c.s.ServiceMapAvailable:
		it.miss("service-map", "service-manager membership unavailable: "+c.s.ServiceMapError, "service-manager")
	case p.ServiceLabel != "":
		// Only reachable when policy overrides the service class.
		it.add("service-overridden", "service-manager job "+nameRedactor.String(p.ServiceLabel)+"; service protection removed by policy override", "policy", Supports)
	default:
		it.add("not-service", "not a service-manager job", "service-manager", Supports)
	}
	if p.LaunchedUnder != "" {
		it.add("launched-under", "launched under "+p.LaunchedUnder, "environment", Supports)
	}
	if it.Activity == ActivityUnknown {
		reason := c.s.SamplingError
		if reason == "" {
			reason = "no sample for this process"
		}
		it.miss("activity", "CPU activity unknown: "+reason, "ps-sample")
	}
	if p.State == proc.StateUnknown {
		it.miss("state", "process state unknown", "process-table")
	}
	if len(it.Missing) > 0 {
		it.set(taxonomy.VerdictUnknown, "required evidence missing: "+it.Missing[0].Fact)
		return
	}
	if p.State == proc.StateZombie || p.State == proc.StateStopped {
		it.set(taxonomy.VerdictUnknown, "process is "+string(p.State))
		return
	}
	switch {
	case it.Activity == ActivityBusy && c.opt.IgnoreActivity:
		it.add("activity-ignored", fmt.Sprintf("CPU %.1f%% over %s (activity not a blocker for runaway evaluation)", *p.CPUPercent, c.s.SamplingWindow), "ps-sample", Supports)
	case it.Activity == ActivityBusy:
		it.add("busy", fmt.Sprintf("CPU %.1f%% over %s", *p.CPUPercent, c.s.SamplingWindow), "ps-sample", Blocks)
		it.set(taxonomy.VerdictInUse, "busy during the sampling window")
		return
	default:
		it.add("idle", fmt.Sprintf("CPU %.1f%% over %s", *p.CPUPercent, c.s.SamplingWindow), "ps-sample", Supports)
	}
	age := c.s.Taken.Sub(p.StartTime)
	if age < c.pol.GracePeriod {
		it.add("young", fmt.Sprintf("age %s is within the %s start-up grace period", age.Round(time.Second), c.pol.GracePeriod), "process-table", Blocks)
		it.set(taxonomy.VerdictInUse, "within the start-up grace period")
		return
	}
	it.add("past-grace", fmt.Sprintf("age %s exceeds the %s grace period", age.Round(time.Second), c.pol.GracePeriod), "process-table", Supports)
	if p.HasTTY {
		it.add("tty", "has a controlling terminal", "process-table", Blocks)
		it.set(taxonomy.VerdictInUse, "has a controlling terminal")
		return
	}
	it.add("no-tty", "no controlling terminal", "process-table", Supports)
	it.add("owned", "owned by the invoking user", "process-table", Supports)
	it.add("worker-role", "worker role "+string(it.Role), "recognition", Supports)
	it.add("no-protection", "no protected class or rule applies", "policy", Supports)
	if it.Activity == ActivityBusy {
		// Only reachable with IgnoreActivity (runaway evaluation).
		it.set(taxonomy.VerdictOrphanCandidate, "detached worker past grace with no protection; busy, activity not considered (runaway evaluation)")
		return
	}
	it.set(taxonomy.VerdictOrphanCandidate, "detached idle worker past grace with no protection")
}

// memberBlock explains why a descendant cannot join an orphan tree, or "".
func (c *classifier) memberBlock(d *Item) string {
	p := d.Process
	switch {
	case c.selfSet[p.PID]:
		return "is agent-reaper or its ancestor"
	case p.UID != c.s.CurrentUID:
		return "owned by another user"
	case !p.DetailsReadable:
		return "details unreadable"
	case d.Activity != ActivityIdle && !(c.opt.IgnoreActivity && d.Activity == ActivityBusy):
		return "activity " + d.Activity
	case p.State == proc.StateZombie || p.State == proc.StateStopped || p.State == proc.StateUnknown:
		return "state " + string(p.State)
	case p.HasTTY:
		return "has a controlling terminal"
	case d.Role != taxonomy.RoleNone && !taxonomy.WorkerRole(d.Role):
		return "has non-worker role " + string(d.Role)
	case c.s.Taken.Sub(p.StartTime) < c.pol.GracePeriod:
		return "is within the start-up grace period"
	}
	if class, _, _ := c.ownProtection(d); class != "" {
		return "protected (" + class + ")"
	}
	if d.Verdict == taxonomy.VerdictProtected && d.Protection != nil {
		return "protected (" + d.Protection.Class + ")"
	}
	if h, k := c.supervisedBy(d); h != "" {
		return fmt.Sprintf("carries supervised-child marker %s while a %s supervisor is running", k, h)
	}
	return ""
}

func (c *classifier) checkTree(root *Item) {
	desc := c.s.Descendants(root.Process.PID)
	inTree := map[int]bool{root.Process.PID: true}
	for _, d := range desc {
		inTree[d.PID] = true
	}
	for _, unseen := range []struct {
		m    map[int]int
		what string
	}{{c.s.ChangedPPID, "changed identity during collection"}, {c.s.LatePPID, "started during collection"}} {
		for pid, ppid := range unseen.m {
			if inTree[ppid] {
				// A member that was not fully observed (dropped or new) means the
				// tree's eligibility cannot be established.
				root.add("tree-blocked", fmt.Sprintf("descendant %d %s", pid, unseen.what), "process-table", Blocks)
				root.set(taxonomy.VerdictUnknown, fmt.Sprintf("descendant %d %s", pid, unseen.what))
				return
			}
		}
	}
	for _, d := range desc {
		di := c.items[d.PID]
		if di == nil {
			continue
		}
		if why := c.memberBlock(di); why != "" {
			root.add("tree-blocked", fmt.Sprintf("descendant %d (%s) %s", d.PID, name(d), why), "process-table", Blocks)
			if di.Activity == ActivityBusy {
				root.set(taxonomy.VerdictInUse, fmt.Sprintf("descendant %d is busy", d.PID))
			} else {
				root.set(taxonomy.VerdictUnknown, fmt.Sprintf("descendant %d is not eligible: %s", d.PID, why))
			}
			return
		}
	}
	for _, d := range desc {
		di := c.items[d.PID]
		if di == nil {
			continue
		}
		di.Evidence, di.Missing, di.Protection = nil, nil, nil
		if di.Rule != "" {
			di.add("recognised", fmt.Sprintf("%s/%s via %s", di.Harness, di.Role, di.Rule), "recognition", Supports)
		}
		di.AgentRelated = true
		di.TreeRoot = root.Process.PID
		dp := di.Process
		di.add("orphan-tree", fmt.Sprintf("member of orphan tree rooted at %d (%s)", root.Process.PID, name(root.Process)), "process-table", Supports)
		di.add("details", "process details fully read", "procargs", Supports)
		di.add("owned", "owned by the invoking user", "process-table", Supports)
		if c.s.ServiceMapAvailable && dp.ServiceLabel == "" {
			di.add("not-service", "not a service-manager job", "service-manager", Supports)
		}
		if di.Activity == ActivityBusy {
			di.add("activity-ignored", fmt.Sprintf("CPU %.1f%% over %s (activity not a blocker for runaway evaluation)", *dp.CPUPercent, c.s.SamplingWindow), "ps-sample", Supports)
		} else {
			di.add("idle", fmt.Sprintf("CPU %.1f%% over %s", *dp.CPUPercent, c.s.SamplingWindow), "ps-sample", Supports)
		}
		di.add("past-grace", fmt.Sprintf("age %s exceeds the %s grace period", c.s.Taken.Sub(dp.StartTime).Round(time.Second), c.pol.GracePeriod), "process-table", Supports)
		di.add("no-tty", "no controlling terminal", "process-table", Supports)
		if di.Role == taxonomy.RoleNone {
			di.add("worker-role", "unrecognised child of an orphaned worker", "recognition", Supports)
		} else {
			di.add("worker-role", "worker role "+string(di.Role), "recognition", Supports)
		}
		di.add("no-protection", "no protected class or rule applies", "policy", Supports)
		di.set(taxonomy.VerdictOrphanCandidate, fmt.Sprintf("member of orphan tree rooted at %d", root.Process.PID))
	}
	if len(desc) > 0 {
		root.add("tree", fmt.Sprintf("%d descendant(s), all eligible", len(desc)), "process-table", Supports)
	}
}
