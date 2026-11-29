package monitor

import (
	"math"
	"testing"
	"time"
)

func fsSample(t time.Time, avail float64, boot string, swapouts float64) Sample {
	return Sample{
		Time: t, Boot: boot,
		Filesystems: []Filesystem{{Key: "~", Total: Num(1000e9), Available: Num(avail), FreeShare: Num(avail / 1000e9)}},
		Swap:        Swap{Swapouts: Num(swapouts)},
	}
}

// SC-007: a known fill rate within ±5% and the right time-to-full.
func TestFillRateAndTimeToFull(t *testing.T) {
	now := fixedNow
	const rate = 10e9 / 3600.0 // 10 GB per hour
	var past []Sample
	for i := 60; i >= 1; i-- {
		at := now.Add(-time.Duration(i) * time.Minute)
		past = append(past, fsSample(at, 500e9+rate*float64(i)*60, "b", 0))
	}
	d := Derive(fsSample(now, 500e9, "b", 0), past, time.Hour)
	f, _ := d.FS("~")
	if !f.FillRate.OK() || math.Abs(f.FillRate.Num-rate)/rate > 0.05 {
		t.Fatalf("fill rate = %+v, want %v ±5%%", f.FillRate, rate)
	}
	if want := 500e9 / rate; math.Abs(f.TimeToFull.Num-want)/want > 0.05 {
		t.Fatalf("time to full = %v, want %v", f.TimeToFull.Num, want)
	}
}

func TestNotFillingAndInsufficientHistory(t *testing.T) {
	now := fixedNow
	past := []Sample{fsSample(now.Add(-30*time.Minute), 400e9, "b", 0)}
	d := Derive(fsSample(now, 500e9, "b", 0), past, time.Hour)
	if f, _ := d.FS("~"); f.TimeToFull.Text != NotFilling || f.FillRate.Num >= 0 {
		t.Fatalf("freeing space = %+v", f)
	}
	// Only a sample younger than window/3 (20 min): insufficient.
	d = Derive(fsSample(now, 500e9, "b", 0), []Sample{fsSample(now.Add(-10*time.Minute), 510e9, "b", 0)}, time.Hour)
	if f, _ := d.FS("~"); f.FillRate.Avail != InsufficientHx || f.TimeToFull.Avail != InsufficientHx {
		t.Fatalf("young history = %+v", f)
	}
	// Older than the window: insufficient too.
	d = Derive(fsSample(now, 500e9, "b", 0), []Sample{fsSample(now.Add(-2*time.Hour), 510e9, "b", 0)}, time.Hour)
	if f, _ := d.FS("~"); f.FillRate.Avail != InsufficientHx {
		t.Fatalf("old history = %+v", f)
	}
}

func TestFutureDatedSamplesIgnored(t *testing.T) {
	now := fixedNow
	past := []Sample{fsSample(now.Add(30*time.Minute), 900e9, "b", 0), fsSample(now, 100e9, "b", 0)}
	d := Derive(fsSample(now, 500e9, "b", 0), past, time.Hour)
	if d.Skipped != 2 {
		t.Fatalf("skipped = %d, want 2 (future and same-instant)", d.Skipped)
	}
	f, _ := d.FS("~")
	if f.FillRate.OK() {
		t.Fatalf("rate from future sample: %+v", f.FillRate)
	}
}

func TestSwapoutsGrewSameBootOnly(t *testing.T) {
	now := fixedNow
	d := Derive(fsSample(now, 1, "b2", 100), []Sample{fsSample(now.Add(-time.Minute), 1, "b1", 50)}, time.Hour)
	if d.SwapoutsGrew.Avail != InsufficientHx {
		t.Fatalf("other boot = %+v", d.SwapoutsGrew)
	}
	d = Derive(fsSample(now, 1, "b1", 100), []Sample{fsSample(now.Add(-2*time.Minute), 1, "b1", 10), fsSample(now.Add(-time.Minute), 1, "b1", 100)}, time.Hour)
	if d.SwapoutsGrew.Text != "no" {
		t.Fatalf("unchanged = %+v (compares with the latest)", d.SwapoutsGrew)
	}
	d = Derive(fsSample(now, 1, "b1", 101), []Sample{fsSample(now.Add(-time.Minute), 1, "b1", 100)}, time.Hour)
	if d.SwapoutsGrew.Text != "yes" {
		t.Fatalf("grew = %+v", d.SwapoutsGrew)
	}
}

// Review pass 5: a different filesystem at the same path (an unmount left the
// bare mount point) never yields a fill rate.
func TestFillRateRequiresSameDevice(t *testing.T) {
	now := fixedNow
	past := fsSample(now.Add(-30*time.Minute), 600e9, "b", 0)
	past.Filesystems[0].Device = 7
	cur := fsSample(now, 500e9, "b", 0)
	cur.Filesystems[0].Device = 9
	if f, _ := Derive(cur, []Sample{past}, time.Hour).FS("~"); f.FillRate.OK() {
		t.Fatalf("rate across devices = %+v", f.FillRate)
	}
	cur.Filesystems[0].Device = 7
	if f, _ := Derive(cur, []Sample{past}, time.Hour).FS("~"); !f.FillRate.OK() {
		t.Fatalf("same device = %+v", f.FillRate)
	}
}
