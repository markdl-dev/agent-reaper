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

// parseLaunchctlList parses `launchctl list` output into PID → label for jobs
// that currently have a PID. Output that does not have the expected header and
// three-column rows is an error, so the service map fails closed.
func parseLaunchctlList(out []byte) (map[int]string, error) {
	res := map[int]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	if !sc.Scan() {
		return nil, fmt.Errorf("launchctl list: empty output")
	}
	if h := strings.Fields(sc.Text()); len(h) != 3 || h[0] != "PID" || h[1] != "Status" || h[2] != "Label" {
		return nil, fmt.Errorf("launchctl list: unexpected header %q", sc.Text())
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 3)
		if len(f) != 3 || f[2] == "" {
			return nil, fmt.Errorf("launchctl list: malformed row %q", line)
		}
		if f[1] != "-" {
			if _, err := strconv.Atoi(f[1]); err != nil {
				return nil, fmt.Errorf("launchctl list: malformed status in %q", line)
			}
		}
		if f[0] == "-" {
			continue // not running
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid <= 0 {
			return nil, fmt.Errorf("launchctl list: malformed pid in %q", line)
		}
		res[pid] = f[2]
	}
	return res, sc.Err()
}

// CounterWindow shares the existing two reads with monitoring. Only
// processes retained by the final identity check reach the caller.
type CounterWindow struct{ First, Last Counter }
type Counter struct {
	At, CPU time.Duration
	RSSKiB  int64
}

// Go uses mach_absolute_time on Darwin and CLOCK_MONOTONIC on Linux.
// Both pause during suspend. Never serialize or reconstruct this origin.
var awakeOrigin = time.Now()

func awakeNow() time.Duration { return time.Since(awakeOrigin) }
