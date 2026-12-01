package monitor

import (
	"fmt"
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
