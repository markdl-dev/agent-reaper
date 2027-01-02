package monitor

import (
	"fmt"
	"math"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

type Activity struct {
	State        string  `json:"state"`
	Reason       string  `json:"reason,omitempty"`
	AwakeSeconds float64 `json:"awake_seconds,omitempty"`
	CPUSeconds   float64 `json:"cpu_seconds,omitempty"`
	RSSBytes     int64   `json:"rss_delta_bytes,omitempty"`
}

type Concurrency struct {
	Additional  Value  `json:"additional_jobs"`
	Heavy       int    `json:"heavy_jobs"`
	Explanation string `json:"explanation"`
}

type reading struct {
	ticks  uint64
	id     proc.Identity
	window proc.CounterWindow
}

func readWindow(p *proc.Process) reading {
	if p.Window == nil || !p.DetailsReadable || p.PID <= 0 || p.UID < 0 || p.StartTime.IsZero() || p.Executable == "" {
		return reading{}
	}
	return reading{p.StartTicks, p.Identity, *p.Window}
}

func delta(old, cur reading) Activity {
	a, b := cur.window.First, cur.window.Last
	if cur.id.PID == 0 {
		return Activity{State: "unknown", Reason: "missing identity or counters"}
	}
	if old.id.PID != 0 {
		// Linux reconstructs StartTime using btime, which moves with
		// clock corrections. Compare raw start ticks within this run.
		if old.ticks != 0 && old.ticks == cur.ticks {
			old.id.StartTime = cur.id.StartTime
		}
		if old.ticks != cur.ticks || !old.id.SameProcess(cur.id) {
			return Activity{State: "unknown", Reason: "process identity changed"}
		}
		a = old.window.Last
	}
	if a.At <= 0 || b.At <= a.At || a.CPU < 0 || b.CPU < a.CPU || a.RSSKiB < 0 || b.RSSKiB < 0 || max(a.RSSKiB, b.RSSKiB) > math.MaxInt64/1024 {
		return Activity{State: "unknown", Reason: "invalid counters or awake interval"}
	}
	state := "quiet"
	if a.CPU != b.CPU || a.RSSKiB != b.RSSKiB {
		state = "active"
	}
	return Activity{State: state, AwakeSeconds: (b.At - a.At).Seconds(), CPUSeconds: (b.CPU - a.CPU).Seconds(), RSSBytes: (b.RSSKiB - a.RSSKiB) * 1024}
}

// Only accepted samples advance the baseline, never a late collector.
func (c *HostCollector) activity(s *Sample) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prev := c.previous
	c.previous = nil
	v := s.Agents
	if v == nil || v.Avail != Avail {
		return
	}
	c.previous = v.windows
	v.windows = nil
	heavy, unknown := 0, 0
	for pid, r := range c.previous {
		d := delta(prev[pid], r)
		if d.State == "unknown" {
			unknown++
		} else if d.CPUSeconds >= .9*d.AwakeSeconds {
			heavy++
		}
	}
	for i := range v.Entries {
		e := &v.Entries[i]
		pid := e.Identity.PID
		d := delta(prev[pid], c.previous[pid])
		e.Activity = &d
	}
	v.Concurrency = advice(s, heavy, unknown)
}

func advice(s *Sample, heavy, unknown int) *Concurrency {
	a := &Concurrency{Heavy: heavy}
	load, use := s.Load.M1, s.CPUUse
	switch {
	case unknown > 0:
		a.Explanation = fmt.Sprintf("activity unknown for %d agent processes", unknown)
	case s.CPUs <= 0 || !load.OK() || !use.OK() || load.Text != "" || use.Text != "" || !(load.Num >= 0 && load.Num <= math.MaxFloat64 && use.Num >= 0 && use.Num <= 1):
		a.Explanation = "missing or invalid CPU capacity, usage or load"
	default:
		busy := use.Num * float64(s.CPUs)
		demand := math.Ceil(max(load.Num, busy, float64(heavy)))
		a.Additional = Num(max(0, float64(s.CPUs)-1-demand))
		a.Explanation = fmt.Sprintf("%d CPUs minus 1 reserved minus peak demand %.0f (1m load %.2f, busy %.2f cores, %d agents using >=0.9 cores each)", s.CPUs, demand, load.Num, busy, heavy)
		return a
	}
	a.Additional = Missing(a.Explanation)
	return a
}
