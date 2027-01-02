package report

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// MonitorSchemaVersion is the status/watch JSON schema version
// (specs/003-resource-monitoring contracts/cli.md).
const MonitorSchemaVersion = 1

type subjectJSON struct {
	State     string `json:"state"`
	Tier      string `json:"tier"`
	Value     any    `json:"value,omitempty"`
	Threshold any    `json:"threshold,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

type historyJSON struct {
	Available    bool       `json:"available"`
	Records      int        `json:"records"`
	Skipped      int        `json:"skipped"`
	Damaged      int        `json:"damaged"`
	InProgress   bool       `json:"in_progress"`
	LastRecorded *time.Time `json:"last_recorded,omitempty"`
	StaleState   bool       `json:"stale_state"`
	Reason       string     `json:"reason,omitempty"`
}

// StatusJSON is the status document (and the body of a watch record).
type StatusJSON struct {
	LossRecovered []int                   `json:"rapid_loss_recovered_scopes,omitempty"`
	Timeline      *monitor.TimelineHealth `json:"timeline,omitempty"`
	LossGaps      []string                `json:"rapid_loss_gaps,omitempty"`
	LossAlerts    []monitor.LossReport    `json:"rapid_loss_alerts,omitempty"`
	V             int                     `json:"v"`
	Type          string                  `json:"type,omitempty"`
	Time          time.Time               `json:"time"`
	Platform      string                  `json:"platform"`
	Boot          string                  `json:"boot"`
	Overall       string                  `json:"overall"`
	Recorded      bool                    `json:"recorded"`
	Reason        string                  `json:"reason,omitempty"`
	History       historyJSON             `json:"history"`
	Sample        monitor.Sample          `json:"sample"`
	Derived       monitor.Derived         `json:"derived"`
	States        map[string]subjectJSON  `json:"states"`
	Transitions   []alert.Event           `json:"transitions"`
	Events        []alert.Event           `json:"events"`
	CapUnmet      bool                    `json:"history_cap_unmet,omitempty"`
	Settings      map[string][]string     `json:"settings"`
	// Growth is each configured growth target, from recorded history
	// (increment C). Labels and subdirectory names are already redacted.
	Growth []monitor.GrowthTargetView `json:"growth,omitempty"`
}

// UnmarshalJSON replaces the whole snapshot so omitted fields cannot
// carry over from the previous watch sample.
func (s *StatusJSON) UnmarshalJSON(data []byte) error {
	type plain StatusJSON
	var wire plain
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	*s = StatusJSON(wire)
	return nil
}

// Status builds the JSON document for a view. home is used for redaction.
func Status(v monitor.View, home string, docType string) StatusJSON {
	r := redact.New(home)
	s := v.Sample
	for i := range s.Filesystems {
		s.Filesystems[i].Path = r.String(s.Filesystems[i].Path)
		s.Filesystems[i].Key = r.String(s.Filesystems[i].Key)
	}
	hj := historyJSON{Available: v.History.Available, Records: v.History.Records, Skipped: v.Derived.Skipped,
		Damaged: v.History.Damaged, InProgress: v.History.InProgress, StaleState: v.Stale, Reason: r.String(v.History.Reason)}
	if v.History.Latest != nil {
		t := v.History.Latest.Sample.Time
		hj.LastRecorded = &t
	}
	obs := map[string]alert.Observation{}
	for _, o := range v.Observations {
		obs[o.Subject] = o
	}
	states := map[string]subjectJSON{}
	for k, st := range v.State.Subjects {
		o := obs[k]
		sj := subjectJSON{State: alert.Display(st), Tier: st.Tier.String(), Reason: r.String(st.Reason)}
		if o.Readable {
			sj.Value = o.Value
			if st.Tier == alert.Critical {
				sj.Threshold = o.CritThreshold
			} else {
				sj.Threshold = o.WarnThreshold
			}
		}
		states[r.String(k)] = sj
	}
	// Subjects without an alert state are still reported (FR-017):
	// not-applicable metrics and derived values lacking history.
	addNA := func(key string, val monitor.Value) {
		if _, ok := states[key]; ok {
			return
		}
		switch val.Avail {
		case monitor.NotApplicable:
			states[key] = subjectJSON{State: "not_applicable", Tier: "ok", Reason: r.String(val.Reason)}
		case monitor.InsufficientHx:
			states[key] = subjectJSON{State: "unknown", Tier: "ok", Reason: "insufficient history"}
		}
	}
	addNA(monitor.SubjPressure, s.Memory.Pressure)
	if _, ok := states[monitor.SubjKernelZone]; !ok {
		reason := "no kernel-zone threshold configured (" + monitor.KernelZoneLabel + ")"
		state := "not_applicable"
		switch kc := s.KernelZone.Count; kc.Avail {
		case monitor.NotApplicable:
			reason = r.String(kc.Reason) + " (" + monitor.KernelZoneLabel + ")"
		case monitor.Unavailable:
			// FR-011: an unreadable counter is unknown, threshold or not.
			state, reason = "unknown", r.String(kc.Reason)+" ("+monitor.KernelZoneLabel+")"
		}
		states[monitor.SubjKernelZone] = subjectJSON{State: state, Tier: "ok", Reason: reason}
	}
	addNA(monitor.SubjWired, s.Memory.WiredShare)
	for _, g := range v.Growth {
		// Growth not yet measured or lacking a baseline is unknown (FR-017).
		addNA(monitor.GrowthSubject(g.Label, ""), monitor.NoHistory("insufficient history"))
	}
	for _, fd := range v.Derived.Filesystems {
		addNA(r.String(monitor.FSTTFSubject(fd.Key)), fd.TimeToFull)
	}
	for _, f := range v.Sample.Filesystems {
		if fd, ok := v.Derived.FS(f.Key); ok && f.FillRateWarning != nil {
			addNA(r.String(monitor.FSRateSubject(f.Key)), fd.FillRate) // configured, awaiting history
		}
	}
	settings := v.Settings
	if settings == nil {
		settings = []string{}
	}
	nd := make([]string, len(settings))
	for i, x := range settings {
		nd[i] = r.String(x)
	}
	tr := v.Transitions
	if tr == nil {
		tr = []alert.Event{}
	}
	return StatusJSON{LossRecovered: v.LossRecovered, Timeline: v.Timeline, LossGaps: v.LossGaps, LossAlerts: v.LossAlerts, V: MonitorSchemaVersion, Type: docType, Time: s.Time, Platform: s.Platform, Boot: s.Boot,
		Overall: v.Overall, Recorded: v.Recorded, Reason: r.String(v.RecordReason), History: hj, Sample: s, Derived: v.Derived,
		States: states, Transitions: redactEvents(r, tr), Events: redactEvents(r, recentWithCurrent(v, 20)),
		CapUnmet: v.CapUnmet, Settings: map[string][]string{"non_default": nd}, Growth: v.Growth}
}

// recentWithCurrent is the recorded events plus, when this sample was
// recorded, its own transitions (which the history was read before).
func recentWithCurrent(v monitor.View, n int) []alert.Event {
	// A recorded sample's own transitions are already in its refreshed
	// history (the recorder reloads history after appending).
	ev := monitor.RecentEvents(v.History, n)
	if ev == nil {
		ev = []alert.Event{}
	}
	return ev
}

func redactEvents(r *redact.Redactor, ev []alert.Event) []alert.Event {
	out := make([]alert.Event, len(ev))
	for i, e := range ev {
		e.Subject = r.String(e.Subject)
		out[i] = e
	}
	return out
}

// WriteStatusJSON writes the status document.
func WriteStatusJSON(w io.Writer, v monitor.View, home string) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(Status(v, home, ""))
}

// WriteWatchJSON writes one watch record as a single JSON line.
func WriteWatchJSON(w io.Writer, v monitor.View, home string) error {
	return json.NewEncoder(w).Encode(Status(v, home, "watch-sample"))
}

func bytesH(v float64) string {
	const g = 1 << 30
	switch {
	case v >= g:
		return fmt.Sprintf("%.1f GiB", v/g)
	case v >= 1<<20:
		return fmt.Sprintf("%.0f MiB", v/(1<<20))
	}
	return fmt.Sprintf("%.0f B", v)
}

func pct(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

func durH(sec float64) string {
	const maxSec = 100 * 365 * 24 * 3600 // beyond any useful horizon; avoids Duration overflow
	if math.IsInf(sec, 0) || math.IsNaN(sec) || sec > maxSec {
		return "more than 100 years"
	}
	d := time.Duration(sec * float64(time.Second))
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return d.Round(time.Second).String()
}

// show renders a value with its formatter, or its unavailability.
func show(v monitor.Value, f func(float64) string) string {
	switch {
	case v.OK() && v.Text != "":
		return v.Text
	case v.OK():
		return f(v.Num)
	case v.Avail == monitor.NotApplicable:
		return "n/a (" + v.Reason + ")"
	case v.Avail == monitor.InsufficientHx:
		return "insufficient history"
	}
	return "unavailable (" + v.Reason + ")"
}

func stateOf(v monitor.View, subject string) string {
	st, ok := v.State.Subjects[subject]
	if !ok {
		return ""
	}
	d := alert.Display(st)
	if d == "unknown" && st.Tier > alert.OK {
		return "unknown (last " + st.Tier.String() + ")"
	}
	return d
}

// WriteStatusText renders the human status (contracts/cli.md layout).
func WriteStatusText(w io.Writer, v monitor.View, home string) error {
	r := redact.New(home)
	s := v.Sample
	var b strings.Builder
	line := func(label, text, subject string) {
		st := ""
		if subject != "" {
			st = stateOf(v, subject)
		}
		fmt.Fprintf(&b, "%-9s %-60s %s\n", label, r.String(text), st)
	}
	fmt.Fprintf(&b, "Host  %s  %d CPUs  overall: %s\n", s.Platform, s.CPUs, strings.ToUpper(v.Overall))
	hist := "History: " + r.String(v.History.Reason)
	if v.History.Available {
		hist = fmt.Sprintf("History: %d samples", v.History.Records)
		if v.History.Latest != nil {
			hist += fmt.Sprintf(" (last recorded %s ago by watch)", time.Since(v.History.Latest.Sample.Time).Round(time.Second))
		}
		if n := v.Derived.Skipped + v.History.Damaged; n > 0 {
			hist += fmt.Sprintf(", %d skipped", n)
		}
		if n := v.History.Skipped + v.History.Damaged; n > 0 {
			hist += fmt.Sprintf("; %d damaged or invalid record(s): watch will not record until the damaged segment is inspected or removed", n)
		}
		if v.Stale {
			hist += "; recorded alert state is stale and was ignored"
		}
	}
	if v.Recorded {
		hist += " | recorded"
		if v.CapUnmet {
			hist += "; history size cap cannot be met (only young or newest segments remain)"
		}
		if v.RecordReason != "" {
			hist += "; " + v.RecordReason
		}
	} else if v.RecordReason != "" {
		hist += " | not recorded: " + v.RecordReason
	} else {
		hist += " | not recorded: status never records"
	}
	b.WriteString(r.String(hist) + "\n")
	if s.Overrun {
		fmt.Fprintf(&b, "Sample overran its time budget: %s\n", strings.Join(s.BudgetReasons, ", "))
	}
	ld := s.Load
	perCPU := "?"
	if ld.M1.OK() && s.CPUs > 0 {
		perCPU = fmt.Sprintf("%.2f", ld.M1.Num/float64(s.CPUs))
	}
	two := func(x float64) string { return fmt.Sprintf("%.2f", x) }
	line("LOAD", fmt.Sprintf("%s / %s / %s (%s per CPU)", show(ld.M1, two), show(ld.M5, two), show(ld.M15, two), perCPU), monitor.SubjLoad)
	cpuState := "ok"
	if !s.CPUUse.OK() {
		cpuState = "unknown"
	}
	fmt.Fprintf(&b, "%-9s %-60s %s\n", "CPU", r.String(show(s.CPUUse, pct)), cpuState)
	m := s.Memory
	line("MEMORY", fmt.Sprintf("available %s (%s)", show(m.Available, bytesH), show(m.AvailableShare, pct)), monitor.SubjMemAvail)
	line("", "pressure "+show(m.Pressure, nil), monitor.SubjPressure)
	line("", fmt.Sprintf("compressed %s  wired %s (%s)", show(m.Compressed, bytesH), show(m.Wired, bytesH), show(m.WiredShare, pct)), monitor.SubjWired)
	grew := ""
	if v.Derived.SwapoutsGrew.OK() && v.Derived.SwapoutsGrew.Text == "yes" {
		grew = "  swap-outs grew"
	}
	line("SWAP", fmt.Sprintf("%s / %s%s", show(s.Swap.Used, bytesH), show(s.Swap.Total, bytesH), grew), monitor.SubjSwap)
	for _, f := range s.Filesystems {
		line("DISK", fmt.Sprintf("%s  free %s (%s)", f.Key, show(f.Available, bytesH), show(f.FreeShare, pct)), monitor.FSFreeSubject(f.Key))
		if fd, ok := v.Derived.FS(f.Key); ok {
			txt := "fill rate " + show(fd.FillRate, func(x float64) string { return bytesH(math.Abs(x)*3600) + "/h" })
			if fd.FillRate.OK() && fd.FillRate.Num < 0 {
				txt = "freeing " + bytesH(-fd.FillRate.Num*3600) + "/h"
			}
			txt += "  full in " + show(fd.TimeToFull, durH)
			ttfState := stateOf(v, monitor.FSTTFSubject(f.Key))
			if ttfState == "" && fd.TimeToFull.Avail == monitor.InsufficientHx {
				ttfState = "unknown" // values lacking history are unknown (FR-017)
			}
			fmt.Fprintf(&b, "%-9s %-60s %s\n", "", r.String(txt), ttfState)
			if f.FillRateWarning != nil {
				rateState := stateOf(v, monitor.FSRateSubject(f.Key))
				if rateState == "" {
					rateState = "unknown" // configured, awaiting history
				}
				fmt.Fprintf(&b, "%-9s %-60s %s\n", "", "fill rate against the configured limit", rateState)
			}
		}
	}
	line("FILES", fmt.Sprintf("%s / %s (%s)", show(s.OpenFiles.Used, func(x float64) string { return fmt.Sprintf("%.0f", x) }),
		show(s.OpenFiles.Limit, func(x float64) string { return fmt.Sprintf("%.0f", x) }), show(s.OpenFiles.Share, pct)), monitor.SubjOpenFiles)
	if kzc := s.KernelZone.Count; kzc.Avail != "" {
		txt := "kalloc.1024 in use " + show(kzc, func(x float64) string { return fmt.Sprintf("%.0f", x) })
		if rt := v.Derived.KernelZoneRate; rt.OK() {
			txt += fmt.Sprintf(" (%+.0f/h)", rt.Num)
		}
		st := stateOf(v, monitor.SubjKernelZone)
		switch {
		case st != "":
		case kzc.Avail == monitor.NotApplicable:
			st = "n/a"
		case kzc.Avail == monitor.Unavailable:
			st = "unknown" // FR-011
		default:
			st = "n/a (no threshold configured)"
		}
		fmt.Fprintf(&b, "%-9s %-60s %s\n", "KERNEL", r.String(txt), st)
		fmt.Fprintf(&b, "%-9s [%s]\n", "", monitor.KernelZoneLabel)
	}
	writeAgents(&b, r, v)
	writeGrowth(&b, r, v)
	writeGateway(&b, r, v)
	writeEvents(&b, r, "TRANSITIONS (this sample)", v.Transitions, !v.Recorded)
	writeEvents(&b, r, "RECENT ALERTS (recorded)", monitor.RecentEvents(v.History, 10), false)
	if len(v.History.Refused) > 0 {
		fmt.Fprintf(&b, "History refused: %s\n", r.String(strings.Join(v.History.Refused, ", ")))
	}
	if len(v.Settings) > 0 {
		b.WriteString("Effective non-default monitoring settings: " + r.String(strings.Join(v.Settings, ", ")) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func writeEvents(b *strings.Builder, r *redact.Redactor, title string, ev []alert.Event, notRecorded bool) {
	if len(ev) == 0 {
		return
	}
	suffix := ""
	if notRecorded {
		suffix = " [not recorded]"
	}
	fmt.Fprintf(b, "%s%s\n", title, suffix)
	sorted := append([]alert.Event(nil), ev...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })
	for _, e := range sorted {
		fmt.Fprintf(b, "  %s\n", r.String(EventLine(e)))
	}
}

// EventLine is one event in human form.
func EventLine(e alert.Event) string {
	s := fmt.Sprintf("%s %s %s→%s", e.Time.Local().Format("2006-01-02 15:04:05"), e.Subject, e.From, e.To)
	if e.Value != nil {
		s += fmt.Sprintf(" (value %v", fmtAny(e.Value))
		if e.Threshold != nil {
			s += fmt.Sprintf(", threshold %v", fmtAny(e.Threshold))
		}
		s += ")"
	}
	if e.Suppressed {
		s += " (suppressed)"
	}
	return s
}

func fmtAny(v any) string {
	if f, ok := v.(float64); ok {
		return fmt.Sprintf("%.4g", f)
	}
	return fmt.Sprint(v)
}

// WriteWatchLine renders one compact watch line plus its events.
func WriteWatchLine(w io.Writer, v monitor.View, home string) error {
	r := redact.New(home)
	s := v.Sample
	// Redact fields before joining them. A header-like key can otherwise
	// mask the device number and everything else on the line.
	parts := []string{s.Time.Local().Format("15:04:05"), r.String(strings.ToUpper(v.Overall))}
	if s.Load.M1.OK() {
		parts = append(parts, fmt.Sprintf("load %.2f", s.Load.M1.Num))
	}
	if s.CPUUse.OK() {
		parts = append(parts, "cpu "+pct(s.CPUUse.Num))
	}
	if s.Memory.AvailableShare.OK() {
		parts = append(parts, "mem avail "+pct(s.Memory.AvailableShare.Num))
	}
	if s.Swap.Used.OK() {
		parts = append(parts, "swap "+bytesH(s.Swap.Used.Num))
	}
	for _, f := range s.Filesystems {
		if f.FreeShare.OK() {
			key := r.String(f.Key)
			if len(v.LossAlerts) > 0 && f.Device != 0 {
				key = fmt.Sprintf("%s (device %d)", key, f.Device)
			}
			parts = append(parts, fmt.Sprintf("disk %s free %s", key, pct(f.FreeShare.Num)))
		}
	}
	if !v.Recorded {
		parts = append(parts, "[not recorded: "+r.String(v.RecordReason)+"]")
	} else {
		if v.RecordReason != "" {
			parts = append(parts, "["+r.String(v.RecordReason)+"]") // e.g. recorded; pruning failed
		}
		if v.CapUnmet {
			parts = append(parts, "[history cap cannot be met]")
		}
	}
	if a := s.Agents; a != nil {
		if a.Avail != monitor.Avail {
			parts = append(parts, "agents unavailable")
		} else {
			n := 0
			for _, e := range a.Entries {
				if e.Flagged() {
					n++
				}
			}
			parts = append(parts, fmt.Sprintf("agents %d flagged", n))
			parts = append(parts, activityLines(a)...)
		}
	}
	if len(v.Growth) > 0 || v.GrowthRecorded > 0 {
		// A target counts when its total or any subdirectory subject warns.
		warn := 0
		for _, g := range v.Growth {
			total, prefix := monitor.GrowthSubject(g.Label, ""), monitor.GrowthSubject(g.Label, "")+"/"
			for k, st := range v.State.Subjects {
				if (k == total || strings.HasPrefix(k, prefix)) && st.Tier > alert.OK {
					warn++
					break
				}
			}
		}
		gp := fmt.Sprintf("growth %d warning", warn)
		if v.GrowthRecorded > 0 {
			gp += fmt.Sprintf(", %d measurement record(s) recorded", v.GrowthRecorded)
		}
		parts = append(parts, gp)
	}
	if p := s.Probe; p != nil {
		gp := "gateway " + r.String(p.Outcome)
		if p.Outcome != monitor.ProbeOK {
			gp += " (" + r.String(p.Reason) + ")"
		}
		parts = append(parts, gp)
	}
	if s.Overrun {
		parts = append(parts, "[overrun: "+r.String(strings.Join(s.BudgetReasons, ","))+"]")
	}
	if len(v.LossRecovered) > 0 {
		parts = append(parts, fmt.Sprintf("[rapid loss scopes recovered %v]", v.LossRecovered))
	}
	if h := v.Timeline; h != nil {
		parts = append(parts, fmt.Sprintf("[timeline %s changes=%d gaps=%v recovered=%v]", h.Status, h.Changes, h.Gaps, h.Recovered))
	}
	if len(v.LossGaps) > 0 {
		parts = append(parts, "[rapid loss: "+r.String(strings.Join(v.LossGaps, ", "))+"]")
	}
	var b strings.Builder
	b.WriteString(strings.Join(parts, "  ") + "\n")
	for _, a := range v.LossAlerts {
		fmt.Fprintf(&b, "    RAPID LOSS device %d %s to %s lost %d bytes, %d unattributed  alert_id=%s\n", a.Device, a.Start.Format(time.RFC3339Nano), a.End.Format(time.RFC3339Nano), a.Lost, a.Unattributed, a.ID)
		if a.SwapDelta != nil {
			fmt.Fprintf(&b, "    Host swap used %+d bytes\n", *a.SwapDelta)
		}
		for _, c := range a.Changes {
			note := ""
			if c.Scope == a.CreditScope {
				note = " (estimated contribution)"
			}
			fmt.Fprintf(&b, "    Scope %d (%s) allocated %+d bytes%s\n", c.Scope, c.Kind, c.Delta, note)
		}
		fmt.Fprintf(&b, "    Matching agent identities at both readings: %d\n", a.AgentMatches)
		for _, g := range a.Gaps {
			fmt.Fprintf(&b, "    Gap: %s\n", g)
		}
		fmt.Fprintf(&b, "    %s\n    %s\n", a.Interpretation, a.Advice)
	}
	for _, e := range v.Transitions {
		b.WriteString("    " + r.String(EventLine(e)) + "\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func cores(x float64) string { return fmt.Sprintf("%.2f cores", x) }

func count(x float64) string { return fmt.Sprintf("%.0f", x) }

// writeAgents renders the agent-process section (FR-012…FR-016): harness
// totals, the top lists, and each flagged or high-CPU process with its
// suggestion. Suggestions are text only; nothing is planned or signalled.
func writeAgents(b *strings.Builder, r *redact.Redactor, v monitor.View) {
	a := v.Sample.Agents
	if a == nil {
		return
	}
	if a.Avail != monitor.Avail {
		fmt.Fprintf(b, "%-9s %s\n", "AGENTS", r.String("unavailable ("+a.Reason+")"))
		writeRetainedAgents(b, r, v)
		return
	}
	for _, line := range activityLines(a) {
		fmt.Fprintf(b, "          %s\n", line)
	}
	var totals []string
	for _, h := range a.Harnesses {
		t := fmt.Sprintf("%s %d procs, %d sessions, %s", h.Harness, h.Processes, h.Sessions, show(h.RSS, bytesH))
		if h.RSSUnread > 0 {
			t += fmt.Sprintf(" (%d unread)", h.RSSUnread)
		}
		totals = append(totals, t)
	}
	if len(totals) == 0 {
		totals = []string{"no agent processes"}
	}
	fmt.Fprintf(b, "%-9s %s\n", "AGENTS", r.String(strings.Join(totals, " | ")))
	label := func(e monitor.AgentEntry) string { return fmt.Sprintf("%s (pid %d)", e.Name, e.Identity.PID) }
	top := func(title string, keys []string, val func(monitor.AgentEntry) string) {
		if len(keys) == 0 {
			return
		}
		var items []string
		for _, k := range keys {
			if e, ok := a.Entry(k); ok {
				items = append(items, label(e)+" "+val(e))
			}
		}
		fmt.Fprintf(b, "%-9s %s: %s\n", "", title, r.String(strings.Join(items, ", ")))
	}
	top("top memory", a.TopRSS, func(e monitor.AgentEntry) string { return show(e.RSS, bytesH) })
	top("top cpu", a.TopCPU, func(e monitor.AgentEntry) string { return show(e.CPUCores, cores) })
	top("top files", a.TopFiles, func(e monitor.AgentEntry) string { return show(e.OpenFiles, count) })
	fmt.Fprintf(b, "%-9s open files measured for %d processes (monitor.fd_cap)\n", "", a.FilesMeasured)
	var flagged, hot []monitor.AgentEntry
	for _, e := range a.Entries {
		switch {
		case e.Flagged():
			flagged = append(flagged, e)
		case len(e.Flags) > 0:
			hot = append(hot, e)
		}
	}
	for _, e := range flagged {
		st := stateOf(v, e.Identity.Subject())
		desc := fmt.Sprintf("flagged %s: rss %s, cpu %s, open files %s [%s]", label(e), show(e.RSS, bytesH),
			show(e.CPUCores, cores), show(e.OpenFiles, count), strings.Join(e.Exceeded, ", "))
		if hasFlag(e.Flags, monitor.FlagPersistentHighCPU) {
			desc += " persistent high CPU"
		}
		fmt.Fprintf(b, "%-9s %-60s %s\n", "", r.String(desc), st)
		for _, l := range agentAdvice(e, a.RunawaysMode) {
			fmt.Fprintf(b, "%-9s   %s\n", "", r.String(l))
		}
	}
	writeRetainedAgents(b, r, v)
	for _, e := range hot {
		fmt.Fprintf(b, "%-9s %s\n", "", r.String(fmt.Sprintf("high CPU (not persistent, not a runaway flag): %s %s [%s]",
			label(e), show(e.CPUCores, cores), strings.Join(e.Exceeded, ", "))))
	}
}

// agentAdvice is the FR-016 text for a flagged process.
func agentAdvice(e monitor.AgentEntry, mode string) []string {
	switch e.Candidate {
	case monitor.CandidateRunaway:
		out := []string{"runaway candidate: " + e.Suggestion}
		if e.ModePermits != nil && *e.ModePermits {
			out = append(out, "the runaways category is in "+mode+" mode, which permits planning it")
		} else {
			out = append(out, "the runaways category is in "+mode+" mode; it must be in plan or apply mode for a plan to include it")
		}
		return append(out, e.CandidateReason)
	case monitor.CandidateProtected:
		return []string{e.CandidateReason + ": " + e.Suggestion}
	}
	return []string{"not a runaway candidate: " + e.CandidateReason}
}

func hasFlag(flags []string, f string) bool {
	for _, x := range flags {
		if x == f {
			return true
		}
	}
	return false
}

// writeRetainedAgents shows each agent subject that keeps a warning tier
// while its process is not flagged in this sample: no longer listed, below
// the threshold but awaiting clear_samples recoveries, or unreadable
// (FR-017, FR-021, DR-016). The state column shows, for example,
// "unknown (last warning)".
func writeRetainedAgents(b *strings.Builder, r *redact.Redactor, v monitor.View) {
	a := v.Sample.Agents
	var retained []string
	for k, st := range v.State.Subjects {
		if !strings.HasPrefix(k, "agent:") || st.Tier == alert.OK {
			continue
		}
		if a != nil && a.Avail == monitor.Avail {
			if e, listed := a.Entry(strings.TrimPrefix(k, "agent:")); listed && e.Flagged() {
				continue // shown with its flags
			}
		}
		retained = append(retained, k)
	}
	sort.Strings(retained)
	for _, k := range retained {
		fmt.Fprintf(b, "%-9s %-60s %s\n", "", r.String(k+": retained warning; it clears after the recovery samples"), stateOf(v, k))
	}
}

// signedBytes renders a size change with its sign.
func signedBytes(x float64) string {
	if x < 0 {
		return "-" + bytesH(-x)
	}
	return "+" + bytesH(x)
}

// hoursH renders a baseline age: whole hours up to three days, then days.
func hoursH(sec float64) string {
	if sec < 72*3600 {
		return fmt.Sprintf("%.0fh", sec/3600)
	}
	return durH(sec)
}

// writeGrowth renders each growth target's last measurement, its growth over
// the baseline and the largest growers (FR-032). Labels and subdirectory
// names were redacted and sanitized when recorded; they are passed through
// the redactor again.
func writeGrowth(b *strings.Builder, r *redact.Redactor, v monitor.View) {
	for i, g := range v.Growth {
		label := ""
		if i == 0 {
			label = "GROWTH"
		}
		e := g.Total
		txt := g.Label + "  " + show(e.Size, bytesH)
		if e.Size.OK() {
			if e.Delta.OK() {
				txt += fmt.Sprintf("  %s in %s", signedBytes(e.Delta.Num), hoursH(e.BaselineAge))
			} else {
				txt += "  growth: " + show(e.Delta, nil)
			}
		}
		if !e.Measured.IsZero() {
			age := v.Sample.Time.Sub(e.Measured)
			if age < 0 {
				age = 0
			}
			txt += fmt.Sprintf(" (measured %s ago)", age.Round(time.Second))
		}
		st := stateOf(v, monitor.GrowthSubject(g.Label, ""))
		if st == "" {
			st = "unknown" // not measured yet, or no baseline (FR-017)
		}
		fmt.Fprintf(b, "%-9s %-60s %s\n", label, r.String(txt), st)
		if len(g.Growers) > 0 {
			var parts []string
			for _, s := range g.Growers {
				parts = append(parts, s.Subdir+" "+signedBytes(s.Delta.Num))
			}
			fmt.Fprintf(b, "%-9s   largest growers: %s\n", "", r.String(strings.Join(parts, ", ")))
		}
		shown := map[string]bool{}
		for _, s := range g.Subdirs {
			shown[s.Subdir] = true
			if st := stateOf(v, monitor.GrowthSubject(g.Label, s.Subdir)); st != "" && st != "ok" {
				fmt.Fprintf(b, "%-9s   %s  %s  %s\n", "", r.String(s.Subdir), r.String(show(s.Delta, signedBytes)), st)
			}
		}
		// Subjects kept in a warning tier but absent from the latest
		// measurement (gone, or the measurement failed) still get a row, so
		// the overall state is explained (FR-017).
		prefix := monitor.GrowthSubject(g.Label, "") + "/"
		var kept []string
		for k, st := range v.State.Subjects {
			if sub, ok := strings.CutPrefix(k, prefix); ok && !shown[sub] && st.Tier > alert.OK {
				kept = append(kept, sub)
			}
		}
		sort.Strings(kept)
		for _, sub := range kept {
			fmt.Fprintf(b, "%-9s   %s  %s  %s\n", "", r.String(sub), "not in the latest measurement", stateOf(v, prefix+sub))
		}
	}
}

// writeGateway states that a loopback request was made, with its address and
// timeout (FR-036).
func writeGateway(b *strings.Builder, r *redact.Redactor, v monitor.View) {
	p := v.Sample.Probe
	if p == nil {
		return
	}
	timeout := time.Duration(p.Timeout * float64(time.Second)).String()
	txt := fmt.Sprintf("loopback GET %s (timeout %s): %s", p.Address, timeout, p.Outcome)
	if p.Outcome == monitor.ProbeOK {
		txt += fmt.Sprintf(", HTTP %d, %.0f ms", p.HTTPStatus, p.Latency*1000)
	} else {
		txt += " (" + p.Reason
		if p.HTTPStatus != 0 {
			txt += fmt.Sprintf(" %d", p.HTTPStatus)
		}
		txt += ")"
	}
	st := stateOf(v, monitor.SubjProbe)
	fmt.Fprintf(b, "%-9s %s  %s\n", "GATEWAY", r.String(txt), st)
}

func activityLines(a *monitor.AgentView) []string {
	var lines []string
	if c := a.Concurrency; c != nil {
		n := "unknown"
		if c.Additional.OK() {
			n = fmt.Sprintf("%.0f", c.Additional.Num)
		}
		lines = append(lines, fmt.Sprintf("additional CPU jobs (advisory): %s; %s", n, c.Explanation))
	}
	for _, e := range a.Entries {
		if d := e.Activity; d != nil {
			detail := d.Reason
			if d.State != "unknown" {
				detail = fmt.Sprintf("%.3fs awake, %.3fs CPU, RSS %+d bytes", d.AwakeSeconds, d.CPUSeconds, d.RSSBytes)
			}
			lines = append(lines, fmt.Sprintf("pid %d %s (%s)", e.Identity.PID, d.State, detail))
		}
	}
	return lines
}
