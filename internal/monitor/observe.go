package monitor

import (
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
			cr := alert.Rule{Direction: alert.Higher, Warning: f64(th.MemoryCompressedShare), Margin: margin}.Eval(cs)
			compMet, compClear = cr.Warn, cr.WarnClear
		default:
			compMet = false
		}
		pressCrit := m.Pressure.OK() && pressureLevel(m.Pressure) == alert.LevelCritical
		cond := alert.Conditions{
			Warn:      w.Warn,
			Crit:      (c.Warn && compMet) || pressCrit,
			WarnClear: w.WarnClear && !pressCrit,
			CritClear: (c.WarnClear || compClear) && !pressCrit,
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
	// At or under the limit: ok whatever the signals (edge case).
	if share <= limit {
		o.Cond = alert.Conditions{WarnClear: share < limit*(1-margin), CritClear: true}
		return o, true
	}
	pressKnown := m.Pressure.OK()
	pressHot := pressKnown && pressureLevel(m.Pressure) != alert.LevelNormal
	grewKnown := d.SwapoutsGrew.OK()
	grew := grewKnown && d.SwapoutsGrew.Text == "yes"
	switch {
	case pressHot || grew:
		o.Cond = alert.Conditions{Warn: true, CritClear: true}
	case !pressKnown && !grewKnown && m.Pressure.Avail != NotApplicable:
		return unreadable(SubjSwap, "swap above the limit and neither pressure nor swap-out activity is readable"), true
	case !grewKnown && m.Pressure.Avail == NotApplicable:
		return unreadable(SubjSwap, "swap above the limit and swap-out activity is not yet known"), true
	default:
		// Readable signals, both calm: the warning condition does not hold and
		// the compound recovery condition is met.
		o.Cond = alert.Conditions{WarnClear: true, CritClear: true}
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
			o.Cond = alert.Conditions{
				Warn:      o.Cond.Warn || a.Warn,
				Crit:      o.Cond.Crit || a.Crit,
				WarnClear: o.Cond.WarnClear && a.WarnClear,
				CritClear: o.Cond.CritClear && a.CritClear,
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
	if f.FillRateWarning != nil && fd.FillRate.OK() {
		perHour := fd.FillRate.Num * time.Hour.Seconds()
		r := alert.Rule{Direction: alert.Higher, Warning: f64(float64(*f.FillRateWarning)), Margin: margin}
		obs = append(obs, numeric(FSRateSubject(f.Key), r, perHour))
	}
	return obs
}
