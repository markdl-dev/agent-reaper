// Package capacity replays a synthetic host timeline without observing a host.
package capacity

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const MaxBytes = 64 << 10

func number(s string) int {
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil || n > 1_000_000_000 {
		return -1
	}
	return int(n)
}

func snapshotBudget(f []string) (int, string, error) {
	invalid := errors.New("invalid capacity snapshot")
	if len(f) != 7 {
		return 0, "", invalid
	}
	var values [7]int
	var reasons []string
	for i, name := range []string{"free space", "floor", "loss rate", "memory pressure", "swap growth", "CPU", "service health"} {
		if f[i] == "?" {
			reasons = append(reasons, "unknown "+name)
			continue
		}
		switch i {
		case 3:
			if f[i] == "high" {
				reasons = append(reasons, "high memory pressure")
			} else if f[i] != "normal" {
				return 0, "", invalid
			}
		case 6:
			if f[i] == "unhealthy" {
				reasons = append(reasons, "unhealthy protected services")
			} else if f[i] != "healthy" {
				return 0, "", invalid
			}
		default:
			values[i] = number(f[i])
			if values[i] < 0 {
				return 0, "", invalid
			}
		}
	}
	if values[5] > 100 {
		return 0, "", invalid
	}
	if values[4] > 0 {
		reasons = append(reasons, "swap growing")
	}
	if values[5] >= 90 {
		reasons = append(reasons, "high CPU")
	}
	if len(reasons) > 0 {
		return 0, strings.Join(reasons, ", "), nil
	}
	return max(0, values[0]-values[1]-values[2]), "", nil
}

// Replay returns no partial decisions for an invalid timeline.
func Replay(input string) (string, error) {
	if len(input) > MaxBytes {
		return "", errors.New("scenario exceeds 64 KiB")
	}
	lines := strings.Split(strings.TrimSpace(input), "\n")
	if len(lines) < 2 || len(lines) > 513 {
		return "", errors.New("expected a snapshot and 1–512 events")
	}
	budget, reason, err := snapshotBudget(strings.Fields(lines[0]))
	if err != nil {
		return "", err
	}
	s := simulation{budget: budget, blocked: reason, byID: make(map[int]*job)}
	fmt.Fprintf(&s.out, "Report only; FIFO; budget=%d MiB after floor, one minute of loss and pressure checks\n", budget)
	for i, line := range lines[1:] {
		if !s.event(strings.Fields(line)) {
			return "", fmt.Errorf("invalid event %d", i+1)
		}
	}
	return s.out.String(), nil
}

type identity struct{ pid, start, uid, executable int }
type job struct {
	id, size, lease, deadline int
	state                     string
	process                   identity
}
type simulation struct {
	now, budget, charged int
	blocked              string
	jobs                 []*job // arrival order, including terminal IDs to prevent replay
	byID                 map[int]*job
	out                  strings.Builder
}

func (s *simulation) log(id int, msg string) {
	fmt.Fprintf(&s.out, "%ds session=%d %s charged=%d MiB\n", s.now, id, msg, s.charged)
}

func (s *simulation) event(f []string) bool {
	if len(f) < 2 {
		return false
	}
	at := number(f[0])
	if at < s.now {
		return false
	}
	kind := f[1]
	count, ok := map[string]int{"tick": 2, "request": 6, "cancel": 3, "start": 7, "finish": 7}[kind]
	if !ok || len(f) != count {
		return false
	}
	var args [5]int
	for i, v := range f[2:] {
		args[i] = number(v)
		if args[i] < 0 || args[i] == 0 && i != 3 {
			return false
		}
	}
	s.advance(at)
	id := args[0]
	j := s.byID[id]
	switch kind {
	case "tick":
		return true
	case "request":
		if j != nil || args[3] == 0 {
			return false
		}
		j = &job{id: id, size: args[1], deadline: at + args[2], lease: args[3], state: "waiting"}
		s.byID[id] = j
		s.jobs = append(s.jobs, j)
		s.admit(j)
	case "cancel":
		if j != nil && (j.state == "held" || j.state == "waiting") {
			s.release(j, "cancelled")
			s.admit(nil)
		} else {
			s.log(id, "ignored")
		}
	case "start", "finish":
		p := identity{args[1], args[2], args[3], args[4]}
		if kind == "start" && j != nil && j.state == "held" && !s.busy(p.pid) {
			j.state, j.process, j.deadline = "running", p, 0
			s.log(id, "running")
		} else if kind == "finish" && j != nil && j.state == "running" && j.process == p {
			s.release(j, "finished")
			s.admit(nil)
		} else {
			s.log(id, "ignored")
		}
	}
	return true
}

func (s *simulation) busy(pid int) bool {
	for _, j := range s.jobs {
		if j.state == "running" && j.process.pid == pid {
			return true
		}
	}
	return false
}

func (s *simulation) release(j *job, reason string) {
	if j.state == "held" || j.state == "running" {
		s.charged -= j.size
	}
	j.state, j.deadline = "closed", 0
	s.log(j.id, reason)
}

// Process intervening deadlines even if the next input jumps over several
// leases. Expire the whole batch before reconsidering the queue.
func (s *simulation) advance(at int) {
	for {
		next := at + 1
		for _, j := range s.jobs {
			if j.deadline > 0 {
				next = min(next, j.deadline)
			}
		}
		if next > at {
			break
		}
		s.now = next
		for _, j := range s.jobs {
			if j.deadline != next {
				continue
			}
			if j.state == "held" {
				s.release(j, "expired")
			} else {
				s.release(j, "timed out")
			}
		}
		s.admit(nil)
	}
	s.now = at
}

// Each qualification charges the shared budget before the next check.
func (s *simulation) admit(arrival *job) {
	for _, j := range s.jobs {
		if j.state != "waiting" {
			continue
		}
		if j.size > s.budget-s.charged {
			if arrival != nil {
				reason := "waiting: disk"
				if s.blocked != "" {
					reason = "defer: " + s.blocked
				} else if arrival != j {
					reason = fmt.Sprintf("waiting: behind %d", j.id)
				}
				s.log(arrival.id, fmt.Sprintf("%s until %ds", reason, arrival.deadline))
			}
			return
		}
		s.charged += j.size
		j.state, j.deadline = "held", s.now+j.lease
		s.log(j.id, fmt.Sprintf("qualified until %ds", j.deadline))
	}
}
