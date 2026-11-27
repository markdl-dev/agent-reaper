package proc

import (
	"bufio"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// sample is one reading of a process's resident memory and cumulative CPU time.
type sample struct {
	RSSKiB int64
	CPU    time.Duration
}

// parsePSSamples parses `ps -axo pid=,rss=,time=` output.
func parsePSSamples(out []byte) (map[int]sample, error) {
	res := map[int]sample{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		rss, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			continue
		}
		cpu, err := ParseCPUTime(f[2])
		if err != nil {
			continue
		}
		res[pid] = sample{RSSKiB: rss, CPU: cpu}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(res) == 0 {
		return nil, fmt.Errorf("ps produced no parseable rows")
	}
	return res, nil
}

// ParseCPUTime parses ps cumulative CPU time: [[dd-]hh:]mm:ss[.ff].
func ParseCPUTime(s string) (time.Duration, error) {
	var days int
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, fmt.Errorf("bad cpu time %q", s)
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, fmt.Errorf("bad cpu time %q", s)
	}
	secs, err := strconv.ParseFloat(parts[len(parts)-1], 64)
	if err != nil {
		return 0, fmt.Errorf("bad cpu time %q", s)
	}
	mins, err := strconv.Atoi(parts[len(parts)-2])
	if err != nil {
		return 0, fmt.Errorf("bad cpu time %q", s)
	}
	hours := 0
	if len(parts) == 3 {
		if hours, err = strconv.Atoi(parts[0]); err != nil {
			return 0, fmt.Errorf("bad cpu time %q", s)
		}
	}
	total := float64(days)*86400 + float64(hours)*3600 + float64(mins)*60 + secs
	return time.Duration(total * float64(time.Second)), nil
}

// cpuPercent computes CPU utilisation (percent of one core) between samples.
func cpuPercent(a, b sample, window time.Duration) float64 {
	if window <= 0 {
		return 0
	}
	d := b.CPU - a.CPU
	if d < 0 {
		d = 0
	}
	return float64(d) / float64(window) * 100
}

// parseLaunchctlList parses `launchctl list` output into PID → label for jobs
// that currently have a PID.
func parseLaunchctlList(out []byte) (map[int]string, error) {
	res := map[int]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	header := true
	for sc.Scan() {
		line := sc.Text()
		if header {
			header = false
			if strings.HasPrefix(line, "PID") {
				continue
			}
		}
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue // "-" means not running
		}
		res[pid] = strings.Join(f[2:], " ")
	}
	return res, sc.Err()
}
