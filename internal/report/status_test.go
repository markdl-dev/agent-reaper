package report

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
)

func TestDurHNoOverflow(t *testing.T) {
	if got := durH(1e12); got != "more than 100 years" {
		t.Fatalf("durH(1e12) = %q", got)
	}
	if got := durH(3 * 24 * 3600); got != "3d 0h" {
		t.Fatalf("durH(3d) = %q", got)
	}
}

func view(recorded bool) monitor.View {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	old := alert.Event{Time: now.Add(-time.Hour), Subject: "load", Kind: alert.KindTier, From: "ok", To: "warning"}
	cur := alert.Event{Time: now, Subject: "swap", Kind: alert.KindTier, From: "ok", To: "warning"}
	return monitor.View{
		Sample:      monitor.Sample{Time: now, Platform: "darwin/arm64"},
		History:     monitor.HistoryView{Available: true, Events: []alert.Event{old}},
		Transitions: []alert.Event{cur},
		Recorded:    recorded,
		CapUnmet:    recorded,
		Overall:     "warning",
	}
}

// Review pass 1/16: a recorded watch sample's own transitions appear in
// "events" exactly once; status (not recorded) shows only recorded history.
func TestEventsIncludeCurrentTransitionsWhenRecorded(t *testing.T) {
	var b bytes.Buffer
	rv := view(true)
	rv.History.Events = append(rv.History.Events, rv.Transitions...) // the recorder's refreshed history
	if err := WriteWatchJSON(&b, rv, ""); err != nil {
		t.Fatal(err)
	}
	var d StatusJSON
	if err := json.Unmarshal(b.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Events) != 2 || d.Events[1].Subject != "swap" || !d.CapUnmet {
		t.Fatalf("recorded events = %+v cap_unmet=%v", d.Events, d.CapUnmet)
	}
	b.Reset()
	if err := WriteStatusJSON(&b, view(false), ""); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Type != "" || d.CapUnmet {
		t.Fatalf("status retained watch fields: type=%q cap_unmet=%v", d.Type, d.CapUnmet)
	}
	if len(d.Events) != 1 || d.Events[0].Subject != "load" {
		t.Fatalf("status events = %+v", d.Events)
	}
}

func TestCapUnmetRendered(t *testing.T) {
	var b bytes.Buffer
	WriteWatchLine(&b, view(true), "")
	if !strings.Contains(b.String(), "history cap cannot be met") {
		t.Fatalf("watch line = %q", b.String())
	}
	b.Reset()
	WriteStatusText(&b, view(true), "")
	if !strings.Contains(b.String(), "history size cap cannot be met") {
		t.Fatalf("status text = %q", b.String())
	}
}

// Review pass 7: the CPU row and a configured fill-rate subject show states.
func TestTextShowsCPUAndFillRateStates(t *testing.T) {
	v := view(false)
	v.Sample.CPUUse = monitor.Missing("iostat: permission denied")
	limit := int64(1 << 30) // the fs.rate subject exists only when a limit is configured
	v.Sample.Filesystems = []monitor.Filesystem{{Key: "~", Available: monitor.Num(1e9), FreeShare: monitor.Num(0.5), FillRateWarning: &limit}}
	v.Derived.Filesystems = []monitor.FSDerived{{Key: "~", FillRate: monitor.Num(1e6), TimeToFull: monitor.Num(1e6)}}
	v.State = alert.State{Subjects: map[string]alert.SubjectState{
		monitor.FSRateSubject("~"): {Tier: alert.Warning, Readable: true},
		monitor.FSTTFSubject("~"):  {Tier: alert.OK, Readable: true},
	}}
	var b bytes.Buffer
	WriteStatusText(&b, v, "")
	out := b.String()
	if !strings.Contains(out, "unavailable (iostat: permission denied)") || !strings.Contains(out, "unknown") {
		t.Fatalf("CPU row lacks its unknown state:\n%s", out)
	}
	if !strings.Contains(out, "configured limit") || !strings.Contains(out, "warning") {
		t.Fatalf("fill-rate state not rendered:\n%s", out)
	}
}

// Review pass 12: a recorded sample whose pruning failed says so in text.
func TestWatchLineShowsPruneFailure(t *testing.T) {
	v := view(true)
	v.CapUnmet = false
	v.RecordReason = "recorded; pruning failed: could not prune s-20261101-0001.jsonl"
	var b bytes.Buffer
	WriteWatchLine(&b, v, "")
	if !strings.Contains(b.String(), "pruning failed") {
		t.Fatalf("watch line = %q", b.String())
	}
}

// Review pass 18: status says watch will not record over damaged history.
func TestStatusSaysDamagedStopsRecording(t *testing.T) {
	v := view(false)
	v.History.Skipped = 2
	var b bytes.Buffer
	WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "watch will not record") {
		t.Fatalf("status text = %q", b.String())
	}
}

// Pass 20: not-applicable and insufficient-history subjects are reported.
func TestStatesIncludeNAAndInsufficient(t *testing.T) {
	v := view(false)
	v.Sample.Memory.Pressure = monitor.NA("not available on Linux")
	v.Sample.Filesystems = []monitor.Filesystem{{Key: "~", Available: monitor.Num(1), FreeShare: monitor.Num(0.5)}}
	v.Derived.Filesystems = []monitor.FSDerived{{Key: "~", FillRate: monitor.NoHistory("x"), TimeToFull: monitor.NoHistory("x")}}
	d := Status(v, "", "")
	if d.States["memory.pressure"].State != "not_applicable" || d.States["fs.ttf:~"].State != "unknown" {
		t.Fatalf("states = %+v", d.States)
	}
}

// Pass 24: a configured fill-rate subject awaiting history and a time-to-full
// without history show as unknown in JSON and text.
func TestAwaitingHistoryShownUnknown(t *testing.T) {
	v := view(false)
	w := int64(10 << 30)
	v.Sample.Filesystems = []monitor.Filesystem{{Key: "~", Available: monitor.Num(1), FreeShare: monitor.Num(0.5), FillRateWarning: &w}}
	v.Derived.Filesystems = []monitor.FSDerived{{Key: "~", FillRate: monitor.NoHistory("x"), TimeToFull: monitor.NoHistory("x")}}
	if d := Status(v, "", ""); d.States["fs.rate:~"].State != "unknown" {
		t.Fatalf("states = %+v", d.States)
	}
	var b bytes.Buffer
	WriteStatusText(&b, v, "")
	out := b.String()
	if !strings.Contains(out, "configured limit") || strings.Count(out, "unknown") < 2 {
		t.Fatalf("text:\n%s", out)
	}
}

// T041 / H26: the kernel-zone line carries the label; no output advises a
// restart or reboot.
func TestKernelZoneLabelNoRestartAdvice(t *testing.T) {
	v := view(false)
	v.Sample.KernelZone = monitor.KernelZone{Count: monitor.Num(360214), Label: monitor.KernelZoneLabel}
	v.Derived.KernelZoneRate = monitor.Num(410)
	var b bytes.Buffer
	WriteStatusText(&b, v, "")
	j, _ := json.Marshal(Status(v, "", ""))
	for name, out := range map[string]string{"text": b.String(), "json": string(j)} {
		if !strings.Contains(out, "unverified upstream hypothesis") {
			t.Errorf("%s lacks the label:\n%s", name, out)
		}
		low := strings.ToLower(out)
		if strings.Contains(low, "restart") || strings.Contains(low, "reboot") {
			t.Errorf("%s advises a restart:\n%s", name, out)
		}
	}
}

func agentsView() monitor.View {
	v := view(false)
	no, yes := false, true
	key := func(pid int) string { return monitor.AgentIdentity{PID: pid, StartUS: 1}.Key() }
	e := func(pid int, flags []string, cand, reason, sugg string, permits *bool) monitor.AgentEntry {
		return monitor.AgentEntry{Identity: monitor.AgentIdentity{PID: pid, StartUS: 1}, Name: "node", Harness: "claude-code",
			RSS: monitor.Num(512 << 20), CPUCores: monitor.Num(0.1), OpenFiles: monitor.Missing(monitor.NotMeasured),
			Flags: flags, Exceeded: []string{"rss ≥ 64 MiB"}, Candidate: cand, CandidateReason: reason, Suggestion: sugg, ModePermits: permits}
	}
	v.Sample.Agents = &monitor.AgentView{Avail: monitor.Avail, RunawaysMode: "report",
		Harnesses: []monitor.HarnessTotal{{Harness: "claude-code", Processes: 3, Sessions: 1, RSS: monitor.Num(1 << 30)}},
		TopRSS:    []string{key(1)}, TopCPU: []string{}, TopFiles: []string{},
		Entries: []monitor.AgentEntry{
			e(1, []string{monitor.FlagRSS}, monitor.CandidateRunaway, "meets …; plan re-checks it over its own stability window", "agent-reaper plan --runaway 1", &no),
			e(2, []string{monitor.FlagRSS}, monitor.CandidateProtected, "protected (harness-supervised)", "use the owning harness's own controls (claude-code)", nil),
			e(3, []string{monitor.FlagRSS}, monitor.CandidateNone, "has a terminal", "", nil),
			e(4, []string{monitor.FlagHighCPU}, monitor.CandidateRunaway, "x", "agent-reaper plan --runaway 4", &yes),
		}}
	return v
}

// FR-012…FR-016: the agent section shows totals, top lists, and per flagged
// process the matching advice; plain high CPU is not shown as a runaway.
func TestAgentSectionText(t *testing.T) {
	var b bytes.Buffer
	if err := WriteStatusText(&b, agentsView(), ""); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"AGENTS    claude-code 3 procs, 1 sessions, 1.0 GiB",
		"top memory: node (pid 1) 512 MiB",
		"runaway candidate: agent-reaper plan --runaway 1",
		"the runaways category is in report mode; it must be in plan or apply mode",
		"re-checks",
		"protected (harness-supervised): use the owning harness's own controls (claude-code)",
		"not a runaway candidate: has a terminal",
		"high CPU (not persistent, not a runaway flag): node (pid 4)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "--runaway 4") {
		t.Errorf("plain high CPU got a plan command:\n%s", out)
	}
	if n := strings.Count(out, "agent-reaper plan"); n != 1 {
		t.Errorf("%d plan commands, want 1:\n%s", n, out)
	}

	v := view(false)
	v.Sample.Agents = &monitor.AgentView{Avail: monitor.Unavailable, Reason: "time budget"}
	b.Reset()
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "AGENTS    unavailable (time budget)") {
		t.Errorf("unavailable view:\n%s", b.String())
	}
	b.Reset()
	_ = WriteWatchLine(&b, agentsView(), "")
	if !strings.Contains(b.String(), "agents 3 flagged") {
		t.Errorf("watch line: %s", b.String())
	}
}

func TestAgentSectionJSON(t *testing.T) {
	var b bytes.Buffer
	if err := WriteStatusJSON(&b, agentsView(), ""); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Sample struct {
			Agents struct {
				Entries []struct {
					Suggestion  string `json:"suggestion"`
					ModePermits *bool  `json:"mode_permits"`
				} `json:"entries"`
			} `json:"agents"`
		} `json:"sample"`
	}
	if err := json.Unmarshal(b.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if es := d.Sample.Agents.Entries; len(es) != 4 || es[0].Suggestion != "agent-reaper plan --runaway 1" || es[0].ModePermits == nil {
		t.Errorf("agents JSON: %+v", d.Sample.Agents)
	}
}

// The KERNEL line is shown as n/a with its reason and label on Linux, and as
// unknown when the counter is unreadable; JSON states agree.
func TestKernelLineNAAndUnknown(t *testing.T) {
	v := view(false)
	v.Sample.KernelZone = monitor.KernelZone{Count: monitor.NA("macOS only"), Label: monitor.KernelZoneLabel}
	var b bytes.Buffer
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "kalloc.1024 in use n/a (macOS only)") || !strings.Contains(b.String(), monitor.KernelZoneLabel) {
		t.Fatalf("linux kernel line:\n%s", b.String())
	}
	v.Sample.KernelZone.Count = monitor.Missing("zprint: permission denied")
	b.Reset()
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "unavailable (zprint: permission denied)") || !strings.Contains(b.String(), "unknown") {
		t.Fatalf("unavailable kernel line:\n%s", b.String())
	}
	if st := Status(v, "", "").States[monitor.SubjKernelZone]; st.State != "unknown" {
		t.Fatalf("kernel_zone state = %+v, want unknown", st)
	}
}

// A retained agent warning whose process is no longer listed is rendered.
func TestRetainedAgentWarningRendered(t *testing.T) {
	v := agentsView()
	v.State.Subjects = map[string]alert.SubjectState{"agent:99:5": {Tier: alert.Warning, Readable: true}}
	var b bytes.Buffer
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "agent:99:5: retained warning") {
		t.Fatalf("retained warning not shown:\n%s", b.String())
	}
}

// A retained warning is shown when its process is listed but no longer
// flagged, and when the agent view is unavailable.
func TestRetainedAgentWarningAllStates(t *testing.T) {
	v := agentsView()
	// pid 4 is listed with only high CPU (not flagged).
	v.State.Subjects = map[string]alert.SubjectState{"agent:4:1": {Tier: alert.Warning, Readable: true}}
	var b bytes.Buffer
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "agent:4:1: retained warning") {
		t.Fatalf("listed, unflagged retained warning not shown:\n%s", b.String())
	}
	v.Sample.Agents = &monitor.AgentView{Avail: monitor.Unavailable, Reason: "time budget"}
	v.State.Subjects = map[string]alert.SubjectState{"agent:4:1": {Tier: alert.Warning, Readable: false}}
	b.Reset()
	_ = WriteStatusText(&b, v, "")
	if !strings.Contains(b.String(), "agent:4:1: retained warning") || !strings.Contains(b.String(), "unknown (last warning)") {
		t.Fatalf("retained warning with unavailable view:\n%s", b.String())
	}
}

func TestLossWatchReuse(t *testing.T) {
	samples := []monitor.Filesystem{
		{Total: monitor.Num(1 << 53), ExactTotal: 1 << 53, Available: monitor.Num(1 << 53), ExactAvailable: 1 << 53},
		{Total: monitor.Num(1 << 53), ExactTotal: 1 << 53, Available: monitor.Num(1 << 52)},
		{Total: monitor.Num(1 << 54), ExactTotal: 1 << 54, Available: monitor.Num(1 << 53), ExactAvailable: 1<<53 + 1},
		{Total: monitor.Num(1 << 54), ExactTotal: 1 << 54, Available: monitor.Num(1 << 53), ExactAvailable: 1 << 53},
		{Total: monitor.Num(1 << 52), Available: monitor.Num(1 << 51)},
	}
	var buf bytes.Buffer
	v := view(true)
	for _, f := range samples {
		v.Sample.Filesystems = []monitor.Filesystem{f}
		if err := WriteWatchJSON(&buf, v, ""); err != nil {
			t.Fatal(err)
		}
		v.Sample.Time = v.Sample.Time.Add(time.Minute)
	}
	dec := json.NewDecoder(&buf)
	var doc StatusJSON
	for i, want := range samples {
		if err := dec.Decode(&doc); err != nil {
			t.Fatalf("sample %d: %v", i, err)
		}
		if len(doc.Sample.Filesystems) != 1 {
			t.Fatalf("sample %d: %v", i, doc.Sample.Filesystems)
		}
		got := doc.Sample.Filesystems[0]
		if got.ExactTotal != want.ExactTotal || got.ExactAvailable != want.ExactAvailable {
			t.Fatalf("sample %d: exact counts (%d, %d), want (%d, %d)", i, got.ExactTotal, got.ExactAvailable, want.ExactTotal, want.ExactAvailable)
		}
	}
}

func TestLossWatchReuseAfterCrossing(t *testing.T) {
	crossing := view(true)
	crossing.LossAlerts = []monitor.LossReport{{Device: 4, Lost: 3 << 30}}
	crossing.LossGaps = []string{"missing swap"}
	clean := view(true)
	clean.Sample.Time = crossing.Sample.Time.Add(time.Minute)
	var buf bytes.Buffer
	for _, v := range []monitor.View{crossing, clean} {
		if err := WriteWatchJSON(&buf, v, ""); err != nil {
			t.Fatal(err)
		}
	}
	dec := json.NewDecoder(&buf)
	var doc StatusJSON
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.LossAlerts) != 1 || doc.LossAlerts[0].Device != 4 ||
		len(doc.LossGaps) != 1 || doc.LossGaps[0] != "missing swap" {
		t.Fatalf("crossing alerts=%v gaps=%v", doc.LossAlerts, doc.LossGaps)
	}
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Time.Equal(clean.Sample.Time) || len(doc.LossAlerts) != 0 || len(doc.LossGaps) != 0 {
		t.Fatalf("next sample time=%v alerts=%v gaps=%v", doc.Time, doc.LossAlerts, doc.LossGaps)
	}
}

func TestLossAlertOutput(t *testing.T) {
	v := view(true)
	v.LossAlerts = []monitor.LossReport{{Device: 4, Lost: 3000000000, Start: v.Sample.Time.Add(-time.Minute), End: v.Sample.Time, Unattributed: 42, Interpretation: "Scope 1 persistence is unknown.", Advice: "Recheck", Gaps: []string{"missing swap"}, Changes: []monitor.LossChange{{Scope: 1, Kind: "cache", Delta: 200}}}}
	var b bytes.Buffer
	if err := WriteWatchJSON(&b, v, ""); err != nil {
		t.Fatal(err)
	}
	var doc StatusJSON
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil || len(doc.LossAlerts) != 1 || doc.LossAlerts[0].Unattributed != 42 ||
		doc.LossAlerts[0].Interpretation != v.LossAlerts[0].Interpretation || strings.Count(b.String(), "\n") != 1 {
		t.Fatal(b.String())
	}
	b.Reset()
	if err := WriteWatchLine(&b, v, ""); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"3000000000", "42", "Recheck", "Scope 1 persistence is unknown.", "missing swap", "cache", "200", "11:59:00", "12:00:00"} {
		if !strings.Contains(b.String(), k) {
			t.Fatal(b.String())
		}
	}
}

func TestLossRedactedDeviceSummary(t *testing.T) {
	for _, key := range []string{"/fixture/api-key=[REDACTED]", "/fixture/api-key=fixture-secret"} {
		v := view(true)
		v.Sample.Filesystems = []monitor.Filesystem{{Key: key, Device: 9, FreeShare: monitor.Num(0.4)}}
		v.LossAlerts = []monitor.LossReport{{Device: 9, Lost: 3 << 30}}
		v.LossGaps = []string{"scope 1 (cache) incomplete"}
		v.RecordReason = "authorization: private detail"
		var b bytes.Buffer
		if err := WriteWatchLine(&b, v, ""); err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(b.String(), "\n")
		if !strings.Contains(line, "disk /fixture/api-key=[REDACTED] (device 9) free") ||
			!strings.Contains(line, "[rapid loss: scope 1 (cache) incomplete]") ||
			strings.Contains(b.String(), "fixture-secret") || strings.Contains(b.String(), "private detail") {
			t.Errorf("watch output: %s", b.String())
		}
	}
}

func TestLossDeviceSummary(t *testing.T) {
	v := view(true)
	v.Sample.Filesystems = []monitor.Filesystem{
		{Key: "~", Device: 7, FreeShare: monitor.Num(0.4)},
		{Key: "/fixture/home/data", Device: 9, FreeShare: monitor.Num(0.4)},
	}
	v.LossAlerts = []monitor.LossReport{{Device: 9, Lost: 3 << 30}}
	var b bytes.Buffer
	if err := WriteWatchLine(&b, v, "/fixture/home"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "disk ~/data (device 9)") || !strings.Contains(b.String(), "RAPID LOSS device 9") || strings.Contains(b.String(), "/fixture/home") {
		t.Fatal(b.String())
	}
}

func TestActivityOutput(t *testing.T) {
	v := view(true)
	v.Sample.Agents = &monitor.AgentView{Avail: monitor.Avail, Concurrency: &monitor.Concurrency{Additional: monitor.Num(2), Explanation: "4 CPUs"}, Entries: []monitor.AgentEntry{{Activity: &monitor.Activity{State: "quiet", AwakeSeconds: 3}}}}
	for _, write := range []func(io.Writer, monitor.View, string) error{WriteStatusText, WriteWatchLine, WriteStatusJSON, WriteWatchJSON} {
		var b bytes.Buffer
		if err := write(&b, v, ""); err != nil || !strings.Contains(b.String(), "4 CPUs") || !strings.Contains(b.String(), "quiet") {
			t.Fatal(err, b.String())
		}
	}
}
