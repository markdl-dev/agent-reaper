package monitor

import (
	"sort"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

// Subject keys (data-model.md "Subject key").
const (
	SubjLoad      = "load"
	SubjMemAvail  = "memory.available"
	SubjPressure  = "memory.pressure"
	SubjSwap      = "swap"
	SubjWired     = "memory.wired"
	SubjOpenFiles = "open_files"
	// SubjHostMetrics tracks the availability of every host metric, including
	// those without an alert rule (CPU use, load m5/m15, totals).
	SubjHostMetrics = "host.metrics"
	// SubjKernelZone exists only when a kernel-zone threshold is configured.
	SubjKernelZone = "kernel_zone"
	// SubjAgents tracks the availability of the agent-process view. It is
	// not a host metric and never makes the overall state unknown.
	SubjAgents = "agents"
)

// FSFreeSubject, FSTTFSubject and FSRateSubject name per-filesystem subjects.
func FSFreeSubject(key string) string { return "fs.free:" + key }
func FSTTFSubject(key string) string  { return "fs.ttf:" + key }
func FSRateSubject(key string) string { return "fs.rate:" + key }

func f64(v float64) *float64 { return &v }

func unreadable(subject, reason string) alert.Observation {
	return alert.Observation{Subject: subject, Readable: false, Reason: reason, Host: true}
}

func numeric(subject string, r alert.Rule, v float64) alert.Observation {
	o := alert.Observation{Subject: subject, Readable: true, Cond: r.Eval(v), Value: v, Host: true}
	if r.Warning != nil {
		o.WarnThreshold = *r.Warning
	}
	if r.Critical != nil {
		o.CritThreshold = *r.Critical
	}
	return o
}

func pressureLevel(v Value) alert.Level {
	switch v.Text {
	case "critical":
		return alert.LevelCritical
	case "warning":
		return alert.LevelWarning
	}
	return alert.LevelNormal
}

// Observe maps a sample and its derived values to alert observations using
// the FR-018 rules. Not-applicable metrics and values lacking history are not
// observed, so they never affect the overall state (FR-017).
func Observe(s Sample, d Derived, th policy.Thresholds, margin float64) []alert.Observation {
	var obs []alert.Observation
	add := func(o alert.Observation) { obs = append(obs, o) }

	// Load per CPU.
	switch {
	case !s.Load.M1.OK():
		add(unreadable(SubjLoad, s.Load.M1.Reason))
	case s.CPUs <= 0:
		add(unreadable(SubjLoad, "CPU count unavailable"))
	default:
		add(numeric(SubjLoad, alert.Rule{Direction: alert.Higher, Warning: f64(th.LoadPerCPUWarning), Critical: f64(th.LoadPerCPUCritical), Margin: margin}, s.Load.M1.Num/float64(s.CPUs)))
	}

	m := s.Memory
	// Available memory (compound critical).
	if !m.AvailableShare.OK() {
		add(unreadable(SubjMemAvail, m.AvailableShare.Reason))
	} else {
		share := m.AvailableShare.Num
		warnRule := alert.Rule{Direction: alert.Lower, Warning: f64(th.MemoryAvailableWarning), Margin: margin}
		critRule := alert.Rule{Direction: alert.Lower, Warning: f64(th.MemoryAvailableCritical), Margin: margin}
		w, c := warnRule.Eval(share), critRule.Eval(share)
		// The compressor component: not applicable (Linux) counts as met;
		// unreadable cannot establish critical.
		compMet, compClear := true, false
		switch {
		case m.Compressed.Avail == NotApplicable:
		case m.Compressed.OK() && m.Physical.OK() && m.Physical.Num > 0:
			cs := m.Compressed.Num / m.Physical.Num
			// FR-018: compressed memory must strictly exceed its share.
			compMet = cs > th.MemoryCompressedShare
			compClear = cs < th.MemoryCompressedShare*(1-margin)
		default:
			compMet = false
		}
		// FR-018: available-memory criticality is the share below its critical
		// threshold while compressed memory exceeds its share. Kernel pressure
		// is its own subject (memory.pressure), not a component (decision-21).
		cond := alert.Conditions{
			Warn:      w.Warn,
			Crit:      c.Warn && compMet,
			WarnClear: w.WarnClear,
			CritClear: c.WarnClear || compClear,
		}
		if cond.Crit {
			cond.Warn = true
		}
		add(alert.Observation{Subject: SubjMemAvail, Readable: true, Cond: cond, Value: share,
			WarnThreshold: th.MemoryAvailableWarning, CritThreshold: th.MemoryAvailableCritical, Host: true})
	}

	// Kernel memory-pressure level (categorical; not applicable on Linux).
	switch {
	case m.Pressure.Avail == NotApplicable:
	case !m.Pressure.OK():
		add(unreadable(SubjPressure, m.Pressure.Reason))
	default:
		add(alert.Observation{Subject: SubjPressure, Readable: true, Cond: alert.Category(pressureLevel(m.Pressure)),
			Value: m.Pressure.Text, WarnThreshold: "warning", CritThreshold: "critical", Host: true})
	}

	// Swap (compound, FR-018 and the swap edge case).
	if o, ok := swapObservation(s, d, th, margin); ok {
		add(o)
	}

	// Wired memory share (not applicable on Linux).
	switch {
	case m.WiredShare.Avail == NotApplicable:
	case !m.WiredShare.OK():
		add(unreadable(SubjWired, m.WiredShare.Reason))
	default:
		add(numeric(SubjWired, alert.Rule{Direction: alert.Higher, Warning: f64(th.WiredShareWarning), Margin: margin}, m.WiredShare.Num))
	}

	// Host open files.
	if !s.OpenFiles.Share.OK() {
		add(unreadable(SubjOpenFiles, s.OpenFiles.Share.Reason))
	} else {
		add(numeric(SubjOpenFiles, alert.Rule{Direction: alert.Higher, Warning: f64(th.OpenFilesWarning), Critical: f64(th.OpenFilesCritical), Margin: margin}, s.OpenFiles.Share.Num))
	}

	// Filesystems.
	for _, f := range s.Filesystems {
		obs = append(obs, fsObservations(f, d, th, margin)...)
	}

	// Kernel-zone counter: alert only when the operator configured a
	// threshold (FR-009); never a host metric for the overall state.
	// On a platform without the counter it stays not applicable (FR-017).
	if (th.KernelZoneCountWarning != nil || th.KernelZoneRateWarning != nil) && s.KernelZone.Count.Avail != NotApplicable {
		obs = append(obs, kernelZoneObservation(s, d, th, margin))
	}

	obs = append(obs, agentObservations(s)...)

	// Host metrics without an alert rule still count for availability: any
	// unreadable applicable host metric makes the overall state unknown
	// (FR-017). They share one availability-only subject.
	var missing []string
	for _, m := range s.Metrics() {
		// The kernel-zone count is included: alerting on it is opt-in, but an
		// unreadable counter is unknown like any other metric (FR-011, FR-017).
		if m.Value.Avail == Unavailable {
			missing = append(missing, m.Name)
		}
	}
	if len(missing) == 0 {
		add(alert.Observation{Subject: SubjHostMetrics, Readable: true, Cond: alert.Conditions{WarnClear: true, CritClear: true}, Value: 0.0, Host: true})
	} else {
		add(unreadable(SubjHostMetrics, "unavailable: "+strings.Join(missing, ", ")))
	}
	return obs
}

func swapObservation(s Sample, d Derived, th policy.Thresholds, margin float64) (alert.Observation, bool) {
	m, sw := s.Memory, s.Swap
	if !sw.Used.OK() || !m.Physical.OK() || m.Physical.Num <= 0 {
		r := sw.Used.Reason
		if r == "" {
			r = "physical memory unavailable"
		}
		return unreadable(SubjSwap, r), true
	}
	share := sw.Used.Num / m.Physical.Num
	limit := th.SwapUsedShare
	o := alert.Observation{Subject: SubjSwap, Readable: true, Value: share, WarnThreshold: limit, Host: true}
	pressNA := m.Pressure.Avail == NotApplicable
	pressKnown := m.Pressure.OK()
	pressHot := pressKnown && pressureLevel(m.Pressure) != alert.LevelNormal
	grewKnown := d.SwapoutsGrew.OK()
	grew := grewKnown && d.SwapoutsGrew.Text == "yes"
	// Every applicable signal known and calm: the compound condition is
	// proven false whatever the usage.
	calm := grewKnown && !grew && (pressNA || (pressKnown && !pressHot))
	// At or under the limit: ok whatever the signals (edge case). Recovery is
	// monotonic: usage past the margin, zero usage, or calm signals clear it,
	// exactly as calm signals do above the limit.
	if share <= limit {
		o.Cond = alert.Conditions{WarnClear: share < limit*(1-margin) || share <= 0 || calm, CritClear: true}
		return o, true
	}
	switch {
	case pressHot || grew:
		o.Cond = alert.Conditions{Warn: true, CritClear: true}
	case grewKnown && (pressKnown || pressNA):
		// Every applicable signal is known and calm: the OR condition is
		// proven false and the compound recovery condition is met.
		o.Cond = alert.Conditions{WarnClear: true, CritClear: true}
	default:
		return unreadable(SubjSwap, "swap above the limit and pressure or swap-out activity is not readable"), true
	}
	return o, true
}

func fsObservations(f Filesystem, d Derived, th policy.Thresholds, margin float64) []alert.Observation {
	var obs []alert.Observation
	if !f.FreeShare.OK() || !f.Available.OK() {
		obs = append(obs, unreadable(FSFreeSubject(f.Key), f.FreeShare.Reason))
	} else {
		r := alert.Rule{Direction: alert.Lower, Warning: f64(th.FSFreeWarning), Critical: f64(th.FSFreeCritical), Margin: margin}
		o := numeric(FSFreeSubject(f.Key), r, f.FreeShare.Num)
		if f.FreeBytesWarning != nil || f.FreeBytesCritical != nil {
			abs := alert.Rule{Direction: alert.Lower, Margin: margin}
			if f.FreeBytesWarning != nil {
				abs.Warning = f64(float64(*f.FreeBytesWarning))
			}
			if f.FreeBytesCritical != nil {
				abs.Critical = f64(float64(*f.FreeBytesCritical))
			}
			a := abs.Eval(f.Available.Num)
			shareCond := o.Cond
			o.Cond = alert.Conditions{
				Warn:      shareCond.Warn || a.Warn,
				Crit:      shareCond.Crit || a.Crit,
				WarnClear: shareCond.WarnClear && a.WarnClear,
				CritClear: shareCond.CritClear && a.CritClear,
			}
			// Report the trigger that actually fired: when the absolute
			// threshold triggers a tier the share does not, events carry
			// free bytes against the byte thresholds.
			if (a.Crit && !shareCond.Crit) || (a.Warn && !shareCond.Warn) {
				o.Value = f.Available.Num
				o.WarnThreshold, o.CritThreshold = nil, nil
				if f.FreeBytesWarning != nil {
					o.WarnThreshold = float64(*f.FreeBytesWarning)
				}
				if f.FreeBytesCritical != nil {
					o.CritThreshold = float64(*f.FreeBytesCritical)
				}
			}
		}
		obs = append(obs, o)
	}
	fd, ok := d.FS(f.Key)
	if !ok {
		return obs
	}
	switch {
	case fd.TimeToFull.Avail == InsufficientHx, fd.TimeToFull.Avail == NotApplicable:
	case !fd.TimeToFull.OK():
		obs = append(obs, unreadable(FSTTFSubject(f.Key), fd.TimeToFull.Reason))
	case fd.TimeToFull.Text == NotFilling:
		obs = append(obs, alert.Observation{Subject: FSTTFSubject(f.Key), Readable: true, Value: NotFilling,
			Cond: alert.Conditions{WarnClear: true, CritClear: true}, Host: true})
	default:
		r := alert.Rule{Direction: alert.Lower, Warning: f64(th.TimeToFullWarning.Seconds()), Critical: f64(th.TimeToFullCritical.Seconds()), Margin: margin}
		obs = append(obs, numeric(FSTTFSubject(f.Key), r, fd.TimeToFull.Num))
	}
	if f.FillRateWarning != nil {
		switch {
		case fd.FillRate.OK():
			perHour := fd.FillRate.Num * time.Hour.Seconds()
			r := alert.Rule{Direction: alert.Higher, Warning: f64(float64(*f.FillRateWarning)), Margin: margin}
			obs = append(obs, numeric(FSRateSubject(f.Key), r, perHour))
		case fd.FillRate.Avail == Unavailable:
			obs = append(obs, unreadable(FSRateSubject(f.Key), fd.FillRate.Reason))
		}
	}
	return obs
}

func kernelZoneObservation(s Sample, d Derived, th policy.Thresholds, margin float64) alert.Observation {
	o := alert.Observation{Subject: SubjKernelZone, Readable: true, Cond: alert.Conditions{WarnClear: true, CritClear: true}}
	readable := false
	if th.KernelZoneCountWarning != nil && s.KernelZone.Count.OK() {
		readable = true
		c := alert.Rule{Direction: alert.Higher, Warning: th.KernelZoneCountWarning, Margin: margin}.Eval(s.KernelZone.Count.Num)
		o.Cond.Warn = o.Cond.Warn || c.Warn
		o.Cond.WarnClear = o.Cond.WarnClear && c.WarnClear
		o.Value, o.WarnThreshold = s.KernelZone.Count.Num, *th.KernelZoneCountWarning
	}
	if th.KernelZoneRateWarning != nil && d.KernelZoneRate.OK() {
		readable = true
		c := alert.Rule{Direction: alert.Higher, Warning: th.KernelZoneRateWarning, Margin: margin}.Eval(d.KernelZoneRate.Num)
		if c.Warn && !o.Cond.Warn {
			o.Value, o.WarnThreshold = d.KernelZoneRate.Num, *th.KernelZoneRateWarning
		}
		o.Cond.Warn = o.Cond.Warn || c.Warn
		o.Cond.WarnClear = o.Cond.WarnClear && c.WarnClear
	}
	// A configured rate that cannot be evaluated keeps the subject unknown
	// unless the count already warns (FR-017): a normal count alone must not
	// clear it.
	if th.KernelZoneRateWarning != nil && !d.KernelZoneRate.OK() && !o.Cond.Warn {
		readable = false
	}
	if !readable {
		r := s.KernelZone.Count.Reason
		if r == "" {
			r = "kernel-zone rate lacks history"
		}
		return alert.Observation{Subject: SubjKernelZone, Readable: false, Reason: r}
	}
	return o
}

// agentObservations observes each agent entry under its own subject
// (agent:<pid>:<start>): a flagged process (FR-015) is a warning (FR-018).
// None is a host metric.
func agentObservations(s Sample) []alert.Observation {
	v := s.Agents
	if v == nil {
		return nil
	}
	if v.Avail != Avail {
		return []alert.Observation{{Subject: SubjAgents, Readable: false, Reason: v.Reason}}
	}
	obs := []alert.Observation{{Subject: SubjAgents, Readable: true, Cond: alert.Conditions{WarnClear: true, CritClear: true}, Value: 0.0}}
	for _, e := range v.Entries {
		flagged := e.Flagged()
		o := alert.Observation{Subject: e.Identity.Subject(), Readable: true,
			Cond: alert.Conditions{Warn: flagged, WarnClear: !flagged, CritClear: true}, Value: strings.Join(e.Flags, ",")}
		if flagged {
			o.WarnThreshold = strings.Join(e.Exceeded, ", ")
		}
		obs = append(obs, o)
	}
	return obs
}

// carryAgentSubjects reconciles agent subjects recorded in prev that this
// sample does not observe (alert.Evaluate drops absent subjects). A subject
// still in a warning tier, or recovering, is kept: unreadable (retaining its
// tier, FR-021) when the agent view is unavailable, or as a recovery
// observation when the process is absent from an available view, so the
// warning clears only through clear_samples. Subjects at ok are dropped.
func carryAgentSubjects(prev alert.State, s Sample, obs []alert.Observation) []alert.Observation {
	if s.Agents == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, o := range obs {
		seen[o.Subject] = true
	}
	var keys []string
	for k, st := range prev.Subjects {
		if strings.HasPrefix(k, "agent:") && !seen[k] && (st.Tier > alert.OK || st.Recovery > 0) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []alert.Observation
	for _, k := range keys {
		if s.Agents.Avail != Avail {
			r := s.Agents.Reason
			if r == "" {
				r = "agent view unavailable"
			}
			out = append(out, alert.Observation{Subject: k, Readable: false, Reason: r})
			continue
		}
		if why, ok := s.Agents.Unread[strings.TrimPrefix(k, "agent:")]; ok {
			// Still running but its readings are missing: no evidence of
			// recovery (constitution Principle III).
			out = append(out, alert.Observation{Subject: k, Readable: false, Reason: why})
			continue
		}
		out = append(out, alert.Observation{Subject: k, Readable: true,
			Cond: alert.Conditions{WarnClear: true, CritClear: true}, Value: "not listed (below every threshold, or exited)"})
	}
	return out
}

// holdAgentWarnings keeps a warned agent subject from recovering without a
// reading (FR-021): when its process is listed but not flagged and one of
// its threshold inputs (RSS, CPU or open files) is unavailable, the
// observation becomes unreadable, so the tier is retained and shown as
// unknown. Subjects not in a warning tier are left as observed.
func holdAgentWarnings(prev alert.State, s Sample, obs []alert.Observation) []alert.Observation {
	if s.Agents == nil || s.Agents.Avail != Avail {
		return obs
	}
	for i, o := range obs {
		if !strings.HasPrefix(o.Subject, "agent:") || !o.Readable || o.Cond.Warn {
			continue
		}
		if st, ok := prev.Subjects[o.Subject]; !ok || st.Tier == alert.OK {
			continue
		}
		e, ok := s.Agents.Entry(strings.TrimPrefix(o.Subject, "agent:"))
		if !ok {
			continue
		}
		if why := unreadInputs(e); why != "" {
			obs[i] = alert.Observation{Subject: o.Subject, Readable: false, Reason: why}
		}
	}
	return obs
}
