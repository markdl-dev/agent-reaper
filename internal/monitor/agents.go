package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Agent flags (data-model.md AgentEntry.flags, spec FR-015).
const (
	FlagRSS               = "rss"
	FlagOpenFiles         = "open_files"
	FlagHighCPU           = "high_cpu"
	FlagPersistentHighCPU = "persistent_high_cpu"
)

// Candidate values (data-model.md AgentEntry.candidate, spec FR-016).
const (
	CandidateRunaway   = "runaway_candidate"
	CandidateProtected = "protected"
	CandidateNone      = "not_candidate"
)

// NotMeasured is the open-file reason for a process beyond monitor.fd_cap.
const NotMeasured = "not measured"

// AgentIdentity identifies a process across samples: pid, start time in
// microseconds and a hash of the executable path (never the path itself).
type AgentIdentity struct {
	PID     int    `json:"pid"`
	StartUS int64  `json:"start_us"`
	ExeHash string `json:"exe_hash,omitempty"`
}

// Key is the identity key used by the top lists and the alert subject.
func (i AgentIdentity) Key() string { return fmt.Sprintf("%d:%d", i.PID, i.StartUS) }

// Subject is the alert subject of a flagged agent process.
func (i AgentIdentity) Subject() string { return "agent:" + i.Key() }

// HarnessTotal is one harness's totals (data-model.md AgentView.harnesses).
type HarnessTotal struct {
	Harness   string `json:"harness"`
	Processes int    `json:"processes"`
	Sessions  int    `json:"sessions"`
	// RSS is the sum over processes whose RSS was readable; RSSUnread
	// counts the others, so a partial sum is never presented as complete.
	RSS       Value `json:"rss"`
	RSSUnread int   `json:"rss_unread,omitempty"`
}

// AgentEntry is one agent process (data-model.md AgentEntry). Name, Role,
// Flags, Exceeded, Candidate, CandidateReason, Suggestion and ModePermits are
// display-only and never recorded.
type AgentEntry struct {
	Activity  *Activity     `json:"activity,omitempty"`
	Identity  AgentIdentity `json:"identity"`
	Name      string        `json:"name,omitempty"`
	Harness   string        `json:"harness"`
	Role      string        `json:"role,omitempty"`
	Protected string        `json:"protected,omitempty"`
	RSS       Value         `json:"rss"`       // bytes
	CPUCores  Value         `json:"cpu_cores"` // 1.0 = one full core (FR-040)
	OpenFiles Value         `json:"open_files"`
	Flags     []string      `json:"flags,omitempty"`
	// Exceeded names each threshold met, for example "rss ≥ 4096 MiB".
	Exceeded        []string `json:"exceeded,omitempty"`
	Candidate       string   `json:"candidate,omitempty"`
	CandidateReason string   `json:"candidate_reason,omitempty"`
	Suggestion      string   `json:"suggestion,omitempty"`
	ModePermits     *bool    `json:"mode_permits,omitempty"`
}

// Flagged reports whether the entry is flagged for alerting (FR-015, FR-018):
// a memory or open-file threshold, or persistent high CPU. Plain high CPU is
// shown but is not a runaway flag.
func (e AgentEntry) Flagged() bool {
	for _, f := range e.Flags {
		if f != FlagHighCPU {
			return true
		}
	}
	return false
}

// AgentView is the agent-process part of a sample (data-model.md AgentView).
type AgentView struct {
	windows     map[int]reading
	Concurrency *Concurrency   `json:"concurrency,omitempty"`
	Avail       Availability   `json:"availability"`
	Reason      string         `json:"reason,omitempty"`
	Harnesses   []HarnessTotal `json:"harnesses"`
	TopRSS      []string       `json:"top_rss"`
	TopCPU      []string       `json:"top_cpu"`
	TopFiles    []string       `json:"top_files"`
	Entries     []AgentEntry   `json:"entries"`
	// FilesMeasured counts processes whose open files were counted (≤ fd_cap).
	FilesMeasured int `json:"files_measured"`
	// RunawaysMode is the current runaways category mode (display-only).
	RunawaysMode string `json:"runaways_mode,omitempty"`
	// Unread maps the identity key of each running agent process that is not
	// in Entries and has an unavailable RSS, CPU or open-file reading to the
	// reason. Evaluation uses it so a warned process whose readings are
	// missing stays unknown instead of recovering (constitution Principle
	// III). It is never output or recorded.
	Unread map[string]string `json:"-"`
}

// Entry returns the entry with the identity key.
func (v *AgentView) Entry(key string) (AgentEntry, bool) {
	for _, e := range v.Entries {
		if e.Identity.Key() == key {
			return e, true
		}
	}
	return AgentEntry{}, false
}

// Recorded returns the history projection (data-model.md "Recorded agent
// entry", FR-024): identity, harness, protection, RSS, CPU and open files of
// each entry, plus the totals and top lists. Display-only fields are dropped.
func (v AgentView) Recorded() AgentView {
	out := AgentView{Avail: v.Avail, Reason: v.Reason, FilesMeasured: v.FilesMeasured,
		Harnesses: append([]HarnessTotal(nil), v.Harnesses...),
		TopRSS:    append([]string(nil), v.TopRSS...), TopCPU: append([]string(nil), v.TopCPU...),
		TopFiles: append([]string(nil), v.TopFiles...)}
	for _, e := range v.Entries {
		out.Entries = append(out.Entries, AgentEntry{Identity: e.Identity, Harness: e.Harness, Protected: e.Protected,
			RSS: e.RSS, CPUCores: e.CPUCores, OpenFiles: e.OpenFiles})
	}
	return out
}

// clone returns a deep copy (entries and their slices), so display-only
// changes never alter a sample shared with the recorder.
func (v *AgentView) clone() *AgentView {
	if v == nil {
		return nil
	}
	c := *v
	c.Harnesses = append([]HarnessTotal(nil), v.Harnesses...)
	c.TopRSS, c.TopCPU, c.TopFiles = append([]string(nil), v.TopRSS...), append([]string(nil), v.TopCPU...), append([]string(nil), v.TopFiles...)
	if v.Unread != nil {
		c.Unread = make(map[string]string, len(v.Unread))
		for k, x := range v.Unread {
			c.Unread[k] = x
		}
	}
	c.Entries = make([]AgentEntry, len(v.Entries))
	for i, e := range v.Entries {
		e.Flags = append([]string(nil), e.Flags...)
		e.Exceeded = append([]string(nil), e.Exceeded...)
		if e.ModePermits != nil {
			b := *e.ModePermits
			e.ModePermits = &b
		}
		c.Entries[i] = e
	}
	return &c
}

// AgentCollector takes the process snapshot for the agent view (research
// R12): the F01 collector with the policy sampling window.
type AgentCollector struct {
	Procs     proc.Collector
	Policy    *policy.Policy
	Home      string
	OpenFiles func(ctx context.Context, pids []int) map[int]int
	// Identity re-reads a process's identity after its open files were
	// counted (proc.ReadIdentity in production).
	Identity func(pid int) (*proc.LiveIdentity, error)
}

// Collect returns the agent view of one fresh snapshot. A failed collection
// makes the view unavailable with the reason (FR-011).
func (a *AgentCollector) Collect(ctx context.Context) AgentView {
	snap, err := a.Procs.Collect(ctx, proc.Options{SampleWindow: a.Policy.SamplingWindow, Home: a.Home})
	if err != nil {
		return AgentView{Avail: Unavailable, Reason: reasonOr(err, "process collection failed")}
	}
	if snap == nil {
		return AgentView{Avail: Unavailable, Reason: "process collection returned nothing"}
	}
	return BuildAgentViewChecked(ctx, snap, a.Policy, a.OpenFiles, a.Identity)
}

type agentProc struct {
	p      *proc.Process
	normal *classify.Item
	ign    *classify.Item
	files  Value
}

// BuildAgentView classifies the snapshot twice, as F02's runaway detection
// does (research R12): the normal pass decides protection, and a pass that
// ignores activity decides runaway candidacy. It writes nothing and signals
// nothing (FR-016).
func BuildAgentView(ctx context.Context, snap *proc.Snapshot, pol *policy.Policy, openFiles func(context.Context, []int) map[int]int) AgentView {
	return BuildAgentViewChecked(ctx, snap, pol, openFiles, nil)
}

// BuildAgentViewChecked is BuildAgentView with an identity re-read after the
// open-file count: a count is kept only when the pid still names the same
// process (pid, start time, uid and executable), so a pid reused between
// the snapshot and the count is never attributed to the old identity. A nil
// identity reader skips the check (tests with fake snapshots only).
func BuildAgentViewChecked(ctx context.Context, snap *proc.Snapshot, pol *policy.Policy, openFiles func(context.Context, []int) map[int]int, identity func(int) (*proc.LiveIdentity, error)) AgentView {
	normal := classify.Classify(snap, pol)
	ign := classify.ClassifyWith(snap, pol, classify.Options{IgnoreActivity: true})
	var ps []*agentProc
	for pid, it := range normal.Items {
		// Recognized harnesses only (FR-012): an operator protection rule
		// can mark an unrecognized process agent-related, but it has no
		// harness to total or to defer to.
		if !it.AgentRelated || it.Harness == taxonomy.HarnessNone {
			continue
		}
		ps = append(ps, &agentProc{p: it.Process, normal: it, ign: ign.Items[pid]})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].p.PID < ps[j].p.PID })
	mon := pol.Monitor
	measureFiles(ctx, ps, mon.FDCap, openFiles, identity)

	v := AgentView{Avail: Avail, Harnesses: harnessTotals(ps), TopRSS: []string{}, TopCPU: []string{}, TopFiles: []string{},
		Entries: []AgentEntry{}, RunawaysMode: string(pol.CategoryPolicy(policy.CategoryRunaways).Mode)}
	for _, a := range ps {
		if a.files.OK() {
			v.FilesMeasured++
		}
	}
	v.windows = make(map[int]reading, len(ps))
	entries := map[int]AgentEntry{}
	for _, a := range ps {
		entries[a.p.PID] = agentEntry(a, pol)
		v.windows[a.p.PID] = readWindow(a.p)
	}
	pick := func(val func(AgentEntry) Value) []int {
		var pids []int
		for pid, e := range entries {
			if val(e).OK() {
				pids = append(pids, pid)
			}
		}
		sort.Slice(pids, func(i, j int) bool {
			a, b := val(entries[pids[i]]).Num, val(entries[pids[j]]).Num
			if a != b {
				return a > b
			}
			return pids[i] < pids[j]
		})
		if len(pids) > mon.Top {
			pids = pids[:mon.Top]
		}
		return pids
	}
	keep := map[int]bool{}
	for _, l := range []struct {
		dst *[]string
		val func(AgentEntry) Value
	}{
		{&v.TopRSS, func(e AgentEntry) Value { return e.RSS }},
		{&v.TopCPU, func(e AgentEntry) Value { return e.CPUCores }},
		{&v.TopFiles, func(e AgentEntry) Value { return e.OpenFiles }},
	} {
		for _, pid := range pick(l.val) {
			*l.dst = append(*l.dst, entries[pid].Identity.Key())
			keep[pid] = true
		}
	}
	for pid, e := range entries {
		if len(e.Flags) > 0 { // flagged, or over the CPU threshold (data-model.md AgentView.entries)
			keep[pid] = true
		}
	}
	for _, a := range ps {
		e := entries[a.p.PID]
		if keep[a.p.PID] {
			v.Entries = append(v.Entries, e)
			continue
		}
		if why := unreadInputs(e); why != "" {
			if v.Unread == nil {
				v.Unread = map[string]string{}
			}
			v.Unread[e.Identity.Key()] = why
		}
	}
	return v
}

// unreadInputs names the entry's unavailable threshold inputs, or "".
func unreadInputs(e AgentEntry) string {
	var missing []string
	for _, m := range []struct {
		name string
		v    Value
	}{{"rss", e.RSS}, {"cpu", e.CPUCores}, {"open files", e.OpenFiles}} {
		if !m.v.OK() {
			missing = append(missing, m.name+": "+m.v.Reason)
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "unavailable " + strings.Join(missing, "; ")
}

// measureFiles counts open files for at most fdCap processes, largest RSS
// first (FR-014). Processes beyond the cap are "not measured"; a count the
// helper could not read is unavailable, never 0.
func measureFiles(ctx context.Context, ps []*agentProc, fdCap int, openFiles func(context.Context, []int) map[int]int, identity func(int) (*proc.LiveIdentity, error)) {
	order := append([]*agentProc(nil), ps...)
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i].p.RSSKiB, order[j].p.RSSKiB
		switch {
		case a == nil || b == nil:
			return a != nil && b == nil
		case *a != *b:
			return *a > *b
		}
		return order[i].p.PID < order[j].p.PID
	})
	var pids []int
	for i, a := range order {
		if i >= fdCap {
			a.files = Missing(NotMeasured)
			continue
		}
		pids = append(pids, a.p.PID)
	}
	if len(pids) == 0 {
		return
	}
	var got map[int]int
	if openFiles != nil {
		got = openFiles(ctx, pids)
	}
	for _, a := range order[:len(pids)] {
		n, ok := got[a.p.PID]
		switch {
		case !ok || n < 0:
			a.files = Missing("open-file count unreadable")
		case identity != nil && !sameLive(a.p, identity):
			a.files = Missing("process changed while its open files were counted")
		default:
			a.files = Num(float64(n))
		}
	}
}

func harnessTotals(ps []*agentProc) []HarnessTotal {
	by := map[string]*HarnessTotal{}
	for _, a := range ps {
		h := string(a.normal.Harness)
		t := by[h]
		if t == nil {
			t = &HarnessTotal{Harness: h, RSS: Num(0)}
			by[h] = t
		}
		t.Processes++
		if a.normal.Role == taxonomy.RoleSession && !a.normal.Inherited {
			t.Sessions++
		}
		if a.p.RSSKiB != nil {
			t.RSS.Num += float64(*a.p.RSSKiB) * 1024
		} else {
			t.RSSUnread++
		}
	}
	out := make([]HarnessTotal, 0, len(by))
	for _, t := range by {
		if t.RSSUnread == t.Processes {
			t.RSS = Missing("RSS unreadable")
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Harness < out[j].Harness })
	return out
}

func agentEntry(a *agentProc, pol *policy.Policy) AgentEntry {
	p, it := a.p, a.normal
	e := AgentEntry{
		Identity:  AgentIdentity{PID: p.PID, StartUS: p.StartTime.UnixMicro(), ExeHash: exeHash(p.Executable)},
		Name:      display.Name(p.Executable),
		Harness:   string(it.Harness),
		Role:      string(it.Role),
		RSS:       Missing("RSS unreadable"),
		CPUCores:  Missing("CPU use unavailable"),
		OpenFiles: a.files,
	}
	if e.OpenFiles.Avail == "" {
		e.OpenFiles = Missing(NotMeasured)
	}
	c := pol.Cleanup
	if p.RSSKiB != nil {
		e.RSS = Num(float64(*p.RSSKiB) * 1024)
		if *p.RSSKiB >= c.RunawayRSSMiB*1024 {
			e.Flags = append(e.Flags, FlagRSS)
			e.Exceeded = append(e.Exceeded, fmt.Sprintf("rss ≥ %d MiB", c.RunawayRSSMiB))
		}
	}
	if e.OpenFiles.OK() && e.OpenFiles.Num >= float64(c.RunawayOpenFiles) {
		e.Flags = append(e.Flags, FlagOpenFiles)
		e.Exceeded = append(e.Exceeded, fmt.Sprintf("open files ≥ %d", c.RunawayOpenFiles))
	}
	if p.CPUPercent != nil {
		e.CPUCores = Num(*p.CPUPercent / 100)
		if *p.CPUPercent >= c.RunawayCPUPercent {
			e.Flags = append(e.Flags, FlagHighCPU)
			e.Exceeded = append(e.Exceeded, fmt.Sprintf("cpu ≥ %g%%", c.RunawayCPUPercent))
		}
	}
	if it.Verdict == taxonomy.VerdictProtected && it.Protection != nil {
		e.Protected = it.Protection.Class
	}
	switch ig := a.ign; {
	case it.Verdict == taxonomy.VerdictProtected:
		e.Candidate = CandidateProtected
		e.CandidateReason = "protected (" + display.Path(e.Protected) + ")"
		e.Suggestion = fmt.Sprintf("use the owning harness's own controls (%s)", it.Harness)
	case ig != nil && ig.Verdict == taxonomy.VerdictOrphanCandidate && ig.TreeRoot == 0 && it.Verdict == taxonomy.VerdictOrphanCandidate:
		// Idle: F02 plans it as an orphan, and its runaway selection
		// considers only roots that activity alone keeps from being orphan
		// candidates (plan/runaway.go preCandidates).
		e.Candidate = CandidateNone
		e.CandidateReason = "idle orphan candidate: plan includes it in the orphans category, not as a runaway"
	case ig != nil && ig.Verdict == taxonomy.VerdictOrphanCandidate && ig.TreeRoot == 0:
		permits := pol.CategoryPolicy(policy.CategoryRunaways).Mode.AtLeast(policy.ModePlan)
		e.Candidate = CandidateRunaway
		e.CandidateReason = "meets the runaway-candidate conditions on this sample; plan re-checks it over its own stability window"
		e.Suggestion = fmt.Sprintf("agent-reaper plan --runaway %d", p.PID)
		e.ModePermits = &permits
	case ig != nil && ig.Verdict == taxonomy.VerdictOrphanCandidate:
		e.Candidate = CandidateNone
		e.CandidateReason = fmt.Sprintf("part of the process tree rooted at %d; only a tree root can be named with --runaway", ig.TreeRoot)
	default:
		e.Candidate = CandidateNone
		reason := it.Reason
		if ig != nil {
			reason = ig.Reason
		}
		if reason == "" {
			reason = "does not meet the runaway-candidate conditions"
		}
		e.CandidateReason = display.Path(reason)
	}
	return e
}

func exeHash(exe string) string {
	if exe == "" {
		return ""
	}
	h := sha256.Sum256([]byte(exe))
	return hex.EncodeToString(h[:8])
}

// sameLive reports whether pid still names the snapshot's process.
func sameLive(p *proc.Process, identity func(int) (*proc.LiveIdentity, error)) bool {
	li, err := identity(p.PID)
	if err != nil || li == nil {
		return false
	}
	return p.Identity.SameProcess(proc.Identity{PID: li.PID, StartTime: li.StartTime, UID: li.UID, Executable: li.Exe})
}
