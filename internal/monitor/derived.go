package monitor

import (
	"fmt"
	"sort"
	"time"
)

// FSDerived holds a filesystem's derived values (data-model.md "Derived").
type FSDerived struct {
	Key string `json:"key"`
	// FillRate is in bytes per second; negative means space is being freed.
	FillRate Value `json:"fill_rate"`
	// TimeToFull is in seconds, or the category "not filling".
	TimeToFull Value `json:"time_to_full"`
}

// Derived values computed from recorded history plus the current sample.
type Derived struct {
	Filesystems  []FSDerived `json:"filesystems"`
	SwapoutsGrew Value       `json:"swapouts_grew"` // "yes" or "no"
	// KernelZoneRate is the kernel-zone count change per hour within the same
	// boot (FR-009; labelled as an unverified hypothesis wherever shown).
	KernelZoneRate Value `json:"kernel_zone_rate"`
	// PersistentHighCPU lists the identity keys of agent processes with
	// persistent high CPU (FR-015).
	PersistentHighCPU []string `json:"persistent_high_cpu,omitempty"`
	// Skipped counts history samples ignored for derivation (future-dated).
	Skipped int `json:"skipped,omitempty"`
}

// NotFilling is the time-to-full category when space is not decreasing.
const NotFilling = "not filling"

// Derive computes fill rates, time-to-full and swap-out growth (FR-025).
// past are recorded samples in any order; samples dated after cur are
// ignored and counted (clock moved backwards), so rates are never negative
// because of time or infinite.
func Derive(cur Sample, past []Sample, rateWindow time.Duration) Derived {
	var d Derived
	var usable []Sample
	for _, p := range past {
		if !p.Time.Before(cur.Time) {
			d.Skipped++
			continue
		}
		usable = append(usable, p)
	}
	minAge := rateWindow / 3
	for _, f := range cur.Filesystems {
		fd := FSDerived{Key: f.Key}
		need := fmt.Sprintf("needs a recorded sample at least %s old", minAge.Round(time.Second))
		fd.FillRate, fd.TimeToFull = NoHistory(need), NoHistory(need)
		if !f.Available.OK() {
			fd.FillRate, fd.TimeToFull = Missing("filesystem unavailable"), Missing("filesystem unavailable")
			d.Filesystems = append(d.Filesystems, fd)
			continue
		}
		// The oldest recorded sample inside the window that is old enough.
		var base *Filesystem
		var baseTime time.Time
		for i := range usable {
			age := cur.Time.Sub(usable[i].Time)
			if age < minAge || age > rateWindow {
				continue
			}
			for j := range usable[i].Filesystems {
				pf := &usable[i].Filesystems[j]
				if pf.Key == f.Key && pf.Device == f.Device && pf.Available.OK() && (base == nil || usable[i].Time.Before(baseTime)) {
					base, baseTime = pf, usable[i].Time
				}
			}
		}
		if base != nil {
			dt := cur.Time.Sub(baseTime).Seconds()
			rate := (base.Available.Num - f.Available.Num) / dt
			fd.FillRate = Num(rate)
			if rate <= 0 {
				fd.TimeToFull = Cat(NotFilling)
			} else {
				fd.TimeToFull = Num(f.Available.Num / rate)
			}
		}
		d.Filesystems = append(d.Filesystems, fd)
	}
	d.KernelZoneRate = kernelZoneRate(cur, usable)
	d.SwapoutsGrew = NoHistory("needs a recorded sample from this boot")
	if !cur.Swap.Swapouts.OK() {
		d.SwapoutsGrew = Missing("swap-out count unavailable")
		return d
	}
	var prev *Sample
	for i := range usable {
		p := &usable[i]
		if p.Boot == cur.Boot && cur.Boot != "" && p.Swap.Swapouts.OK() && (prev == nil || p.Time.After(prev.Time)) {
			prev = p
		}
	}
	if prev != nil {
		if cur.Swap.Swapouts.Num > prev.Swap.Swapouts.Num {
			d.SwapoutsGrew = Cat("yes")
		} else {
			d.SwapoutsGrew = Cat("no")
		}
	}
	return d
}

// FS returns the derived values for a filesystem key.
func (d Derived) FS(key string) (FSDerived, bool) {
	for _, f := range d.Filesystems {
		if f.Key == key {
			return f, true
		}
	}
	return FSDerived{}, false
}

// kernelZoneRate compares with the latest recorded sample of the same boot;
// a falling count (a reboot the boot identity missed, or a reset) yields
// insufficient history, never a negative rate.
func kernelZoneRate(cur Sample, past []Sample) Value {
	switch {
	case cur.KernelZone.Count.Avail == NotApplicable:
		return NA(cur.KernelZone.Count.Reason)
	case !cur.KernelZone.Count.OK():
		return Missing("kernel-zone count unavailable")
	}
	var prev *Sample
	for i := range past {
		p := &past[i]
		if p.Boot == cur.Boot && cur.Boot != "" && p.KernelZone.Count.OK() && (prev == nil || p.Time.After(prev.Time)) {
			prev = p
		}
	}
	if prev == nil {
		return NoHistory("needs a recorded sample from this boot")
	}
	dc := cur.KernelZone.Count.Num - prev.KernelZone.Count.Num
	if dc < 0 {
		return NoHistory("count fell since the previous sample")
	}
	return Num(dc / cur.Time.Sub(prev.Time).Hours())
}

// overCPU reports whether a CPU use in cores is at or over a threshold given
// in percent of one core (FR-015), tolerating float rounding of recorded
// values.
func overCPU(cores, thresholdPct float64) bool { return cores*100 >= thresholdPct-1e-9 }

// PersistentHighCPU returns the identity keys of current agent entries at or
// over the CPU threshold whose recorded history shows persistence (FR-015):
// recorded samples of the same identity (pid and start time, so PID reuse
// starts afresh; an exec in place, with a new executable hash, also does)
// span at least persistence, each over the threshold, with no
// two consecutive samples further apart than maxGap. A recorded sample whose
// agent view was available but lacks the identity counts as below the
// threshold; a sample without an available agent view is skipped, so the gap
// is measured across it.
func PersistentHighCPU(cur Sample, past []Sample, thresholdPct float64, persistence, maxGap time.Duration) []string {
	if cur.Agents == nil || cur.Agents.Avail != Avail {
		return nil
	}
	var views []Sample
	for _, p := range past {
		if p.Time.Before(cur.Time) && p.Agents != nil && p.Agents.Avail == Avail {
			views = append(views, p)
		}
	}
	sort.SliceStable(views, func(i, j int) bool { return views[i].Time.After(views[j].Time) })
	var out []string
	for _, e := range cur.Agents.Entries {
		if !e.CPUCores.OK() || !overCPU(e.CPUCores.Num, thresholdPct) {
			continue
		}
		key := e.Identity.Key()
		start, last := cur.Time, cur.Time
		for _, p := range views {
			if last.Sub(p.Time) > maxGap {
				break
			}
			// The same identity includes the same executable: an exec in place
			// keeps pid and start time but starts a new streak.
			pe, ok := p.Agents.Entry(key)
			if !ok || pe.Identity.ExeHash != e.Identity.ExeHash || !pe.CPUCores.OK() || !overCPU(pe.CPUCores.Num, thresholdPct) {
				break
			}
			start, last = p.Time, p.Time
		}
		if cur.Time.Sub(start) >= persistence {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out
}

// applyPersistence returns a copy of the view in which entries listed in keys
// show persistent_high_cpu instead of high_cpu. The input is not modified.
func applyPersistence(v *AgentView, keys []string) *AgentView {
	c := v.clone()
	if c == nil {
		return nil
	}
	set := map[string]bool{}
	for _, k := range keys {
		set[k] = true
	}
	for i := range c.Entries {
		e := &c.Entries[i]
		for j, f := range e.Flags {
			if f == FlagHighCPU && set[e.Identity.Key()] {
				e.Flags[j] = FlagPersistentHighCPU
			}
		}
	}
	return c
}
