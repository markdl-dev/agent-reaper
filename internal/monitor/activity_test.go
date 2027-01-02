package monitor

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

func activityFixture(ps ...*proc.Process) Sample {
	pol := agentPolicy()
	pol.Monitor.Top = 1
	a := BuildAgentView(context.Background(), agentSnapshot(ps...), pol, nil)
	return Sample{CPUs: 8, CPUUse: Num(.125), Load: Load{M1: Num(1)}, Agents: &a}
}

func TestAwakeWatch(t *testing.T) {
	var c HostCollector
	p := orphanWorker(42, 10, 0)
	for i, wall := range []int{0, 12, -3, 25} {
		end := time.Duration(10+i*2) * time.Second
		p.Window = &proc.CounterWindow{First: proc.Counter{At: end - time.Second, CPU: end, RSSKiB: 100}, Last: proc.Counter{At: end, CPU: end, RSSKiB: 100 + int64(i)}}
		s := activityFixture(p)
		s.Time = time.Unix(int64(wall)*3600, 0)
		c.activity(&s)
		a := s.Agents.Entries[0].Activity
		if i == 0 {
			if a.State != "quiet" || a.AwakeSeconds != 1 {
				t.Fatal(a)
			}
		} else if a.State != "active" || a.AwakeSeconds != 2 || a.CPUSeconds != 2 || a.RSSBytes != 1024 || s.Agents.Concurrency.Heavy != 1 {
			t.Fatal(a, s.Agents.Concurrency)
		}
		b, _ := json.Marshal(s.Agents.Recorded())
		if strings.Contains(string(b), "activity") || strings.Contains(string(b), "concurrency") {
			t.Fatal(string(b))
		}
	}
	for _, change := range []func(){func() { p.StartTime = p.StartTime.Add(time.Second) }, func() { p.Executable = "/new/node" }, func() { p.Window = nil }} {
		change()
		s := activityFixture(p)
		c.activity(&s)
		if s.Agents.Entries[0].Activity.State != "unknown" || s.Agents.Concurrency.Additional.OK() {
			t.Fatal(s.Agents)
		}
	}
}

func TestHeavyBeyondTop(t *testing.T) {
	var c HostCollector
	var ps []*proc.Process
	for i := 0; i < 3; i++ {
		p := orphanWorker(40+i, 10, 0)
		p.Window = &proc.CounterWindow{First: proc.Counter{At: time.Second}, Last: proc.Counter{At: 2 * time.Second, CPU: time.Second}}
		ps = append(ps, p)
	}
	s := activityFixture(ps...)
	c.activity(&s)
	if len(s.Agents.Entries) >= 3 || s.Agents.Concurrency.Additional != Num(4) {
		t.Fatal(s.Agents)
	}
	for i := 0; i < 10; i++ {
		s.Load.M1 = Num(9)
		for _, p := range ps {
			p.Window.Last.At += time.Second
			p.Window.Last.CPU += time.Second
		}
		s.Agents = activityFixture(ps...).Agents
		c.activity(&s)
		if s.Agents.Concurrency.Additional != Num(0) {
			t.Fatal(s.Agents.Concurrency)
		}
	}
}

func TestUnknownEvidence(t *testing.T) {
	p := orphanWorker(42, 10, 0)
	p.Window = &proc.CounterWindow{First: proc.Counter{At: time.Second, CPU: time.Second}, Last: proc.Counter{At: 2 * time.Second, CPU: time.Second}}
	old := readWindow(p)
	for _, change := range []func(*reading){
		func(r *reading) { r.id.UID++ }, func(r *reading) { r.id.PID++ }, func(r *reading) { r.id.StartTime = r.id.StartTime.Add(time.Microsecond) }, func(r *reading) { r.id.Executable += "2" },
	} {
		r := old
		r.window.First.At += 2 * time.Second
		r.window.Last.At += 2 * time.Second
		change(&r)
		if d := delta(old, r); d.State != "unknown" || d.Reason != "process identity changed" {
			t.Fatal(d)
		}
	}
	for _, change := range []func(*proc.CounterWindow){
		func(w *proc.CounterWindow) { w.Last.At = w.First.At }, func(w *proc.CounterWindow) { w.Last.CPU = 0 }, func(w *proc.CounterWindow) { w.First.RSSKiB = -1 },
	} {
		r := old
		change(&r.window)
		if d := delta(reading{}, r); d.State != "unknown" {
			t.Fatal(d)
		}
	}
	s := activityFixture(p)
	s.CPUUse = Missing("timeout")
	if advice(&s, 0, 0).Additional.OK() {
		t.Fatal("guessed capacity")
	}
	s.CPUUse = Num(.8)
	if advice(&s, 0, 0).Additional != Num(0) {
		t.Fatal("ignored busy cores")
	}
}

func TestAwakeWatchLinuxStart(t *testing.T) {
	p := orphanWorker(42, 10, 0)
	p.StartTicks = 500
	p.Window = &proc.CounterWindow{First: proc.Counter{At: time.Second}, Last: proc.Counter{At: 2 * time.Second}}
	old := readWindow(p)
	p.Window.Last.At += time.Second
	p.StartTime = p.StartTime.Add(-time.Hour)
	if d := delta(old, readWindow(p)); d.State != "quiet" {
		t.Fatal(d)
	}
	p.StartTime = old.id.StartTime
	p.StartTicks++
	if d := delta(old, readWindow(p)); d.State != "unknown" {
		t.Fatal(d)
	}
}
