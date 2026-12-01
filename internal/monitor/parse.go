package monitor

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Parsers for read-only host sources (research R1, R2, R5). Every parser
// fails on truncated or garbled input; nothing defaults to zero.

// vmStat is the parsed output of /usr/bin/vm_stat.
type vmStat struct {
	PageSize int64
	Pages    map[string]int64 // "free", "inactive", "speculative", "wired down", ...
	Swapouts int64
}

var vmStatHeader = regexp.MustCompile(`^Mach Virtual Memory Statistics: \(page size of (\d+) bytes\)`)

func parseVMStat(out []byte) (vmStat, error) {
	lines := strings.Split(string(out), "\n")
	m := vmStatHeader.FindStringSubmatch(strings.TrimSpace(lines[0]))
	if m == nil {
		return vmStat{}, errors.New("vm_stat: missing page-size header")
	}
	ps, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || ps <= 0 || ps&(ps-1) != 0 {
		return vmStat{}, fmt.Errorf("vm_stat: bad page size %q", m[1])
	}
	v := vmStat{PageSize: ps, Pages: map[string]int64{}, Swapouts: -1}
	for _, ln := range lines[1:] {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			continue
		}
		k, val, ok := strings.Cut(ln, ":")
		if !ok {
			return vmStat{}, fmt.Errorf("vm_stat: malformed line %q", ln)
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(val), "."), 10, 64)
		if err != nil || n < 0 {
			return vmStat{}, fmt.Errorf("vm_stat: bad value in %q", ln)
		}
		k = strings.Trim(strings.TrimSpace(k), `"`)
		switch {
		case k == "Swapouts":
			v.Swapouts = n
		case strings.HasPrefix(k, "Pages "):
			v.Pages[strings.TrimPrefix(k, "Pages ")] = n
		}
	}
	for _, need := range []string{"free", "inactive", "speculative", "wired down", "occupied by compressor"} {
		if _, ok := v.Pages[need]; !ok {
			return vmStat{}, fmt.Errorf("vm_stat: missing %q", need)
		}
	}
	if v.Swapouts < 0 {
		return vmStat{}, errors.New("vm_stat: missing Swapouts")
	}
	return v, nil
}

// parseIOStat returns host CPU use (us+sy)/(us+sy+id) from the last report
// of `iostat -n 0 -c 2 -w 1`. The first report covers time since boot, so at
// least two reports are required.
func parseIOStat(out []byte) (float64, error) {
	var header []string
	var rows [][]string
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) == 0 {
			continue
		}
		if f[0] == "us" {
			header = f
			rows = nil
			continue
		}
		if header != nil {
			rows = append(rows, f)
		}
	}
	if header == nil {
		return 0, errors.New("iostat: missing cpu header")
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[h] = i
	}
	for _, k := range []string{"us", "sy", "id"} {
		if _, ok := idx[k]; !ok {
			return 0, fmt.Errorf("iostat: header lacks %q", k)
		}
	}
	if len(rows) < 2 {
		return 0, errors.New("iostat: fewer than two reports")
	}
	last := rows[len(rows)-1]
	get := func(k string) (float64, error) {
		i := idx[k]
		if i >= len(last) {
			return 0, errors.New("iostat: short report line")
		}
		v, err := strconv.ParseFloat(last[i], 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, fmt.Errorf("iostat: bad %s value %q", k, last[i])
		}
		return v, nil
	}
	us, err := get("us")
	if err != nil {
		return 0, err
	}
	sy, err := get("sy")
	if err != nil {
		return 0, err
	}
	id, err := get("id")
	if err != nil {
		return 0, err
	}
	total := us + sy + id
	if total <= 0 {
		return 0, errors.New("iostat: zero cpu total")
	}
	return (us + sy) / total, nil
}

// parseLoadavgStruct decodes darwin `struct loadavg` (three uint32 fixed
// point values, padding, int64 fscale) from sysctl vm.loadavg.
func parseLoadavgStruct(b []byte) ([3]float64, error) {
	var l [3]float64
	if len(b) < 24 {
		return l, fmt.Errorf("vm.loadavg: %d bytes, want 24", len(b))
	}
	scale := int64(binary.LittleEndian.Uint64(b[16:]))
	if scale <= 0 {
		return l, errors.New("vm.loadavg: invalid fscale")
	}
	for i := range l {
		l[i] = float64(binary.LittleEndian.Uint32(b[4*i:])) / float64(scale)
	}
	return l, nil
}

// parseSwapUsageStruct decodes darwin `struct xsw_usage` (total, avail, used
// as uint64) from sysctl vm.swapusage.
func parseSwapUsageStruct(b []byte) (total, used int64, err error) {
	if len(b) < 24 {
		return 0, 0, fmt.Errorf("vm.swapusage: %d bytes, want at least 24", len(b))
	}
	t := binary.LittleEndian.Uint64(b[0:])
	u := binary.LittleEndian.Uint64(b[16:])
	if u > t || t > 1<<62 {
		return 0, 0, errors.New("vm.swapusage: inconsistent values")
	}
	return int64(t), int64(u), nil
}

// parseTimevalStruct decodes darwin `struct timeval` (int64 sec, int32 usec)
// from sysctl kern.boottime into a stable boot identity.
func parseTimevalStruct(b []byte) (string, error) {
	if len(b) < 12 {
		return "", fmt.Errorf("kern.boottime: %d bytes, want at least 12", len(b))
	}
	sec := int64(binary.LittleEndian.Uint64(b[0:]))
	usec := int32(binary.LittleEndian.Uint32(b[8:]))
	if sec <= 0 || usec < 0 || usec >= 1000000 {
		return "", errors.New("kern.boottime: invalid value")
	}
	return fmt.Sprintf("%d.%06d", sec, usec), nil
}

func parseProcLoadavg(b []byte) ([3]float64, error) {
	var l [3]float64
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return l, errors.New("/proc/loadavg: too few fields")
	}
	for i := range l {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return l, fmt.Errorf("/proc/loadavg: bad value %q", f[i])
		}
		l[i] = v
	}
	return l, nil
}

type cpuTicks struct{ idle, total uint64 }

// parseProcStatCPU reads the aggregate "cpu" line of /proc/stat; idle and
// iowait count as idle.
func parseProcStatCPU(b []byte) (cpuTicks, error) {
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var t cpuTicks
		fields := f[1:]
		if len(fields) > 8 {
			fields = fields[:8] // guest and guest_nice are already included in user and nice
		}
		for i, s := range fields {
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				return cpuTicks{}, fmt.Errorf("/proc/stat: bad value %q", s)
			}
			t.total += v
			if i == 3 || i == 4 { // idle, iowait
				t.idle += v
			}
		}
		return t, nil
	}
	return cpuTicks{}, errors.New("/proc/stat: no aggregate cpu line")
}

func cpuUseBetween(a, b cpuTicks) (float64, error) {
	if b.total <= a.total || b.idle < a.idle {
		return 0, errors.New("/proc/stat: counters did not advance")
	}
	dt := float64(b.total - a.total)
	return (dt - float64(b.idle-a.idle)) / dt, nil
}

// parseMeminfo returns /proc/meminfo values in bytes.
func parseMeminfo(b []byte) (map[string]int64, error) {
	m := map[string]int64{}
	for _, ln := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(ln, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			return nil, fmt.Errorf("/proc/meminfo: empty value for %s", k)
		}
		n, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("/proc/meminfo: bad value for %s", k)
		}
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		m[strings.TrimSpace(k)] = n
	}
	return m, nil
}

func parseProcVMStat(b []byte, key string) (int64, error) {
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Fields(ln)
		if len(f) == 2 && f[0] == key {
			n, err := strconv.ParseInt(f[1], 10, 64)
			if err != nil || n < 0 {
				return 0, fmt.Errorf("/proc/vmstat: bad %s", key)
			}
			return n, nil
		}
	}
	return 0, fmt.Errorf("/proc/vmstat: missing %s", key)
}

func parseFileNr(b []byte) (used, limit int64, err error) {
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return 0, 0, errors.New("/proc/sys/fs/file-nr: too few fields")
	}
	alloc, err1 := strconv.ParseInt(f[0], 10, 64)
	unused, err3 := strconv.ParseInt(f[1], 10, 64)
	l, err2 := strconv.ParseInt(f[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || alloc < 0 || unused < 0 || unused > alloc || l <= 0 {
		return 0, 0, errors.New("/proc/sys/fs/file-nr: bad values")
	}
	return alloc - unused, l, nil // allocated minus allocated-but-unused handles
}

// parseZprint returns the larger in-use element count (7th column) of the
// data.kalloc.1024 and data_shared.kalloc.1024 zones from
// `/usr/bin/zprint kalloc.1024`. Without root the size columns read 0K but the
// counts are real (research R3). Neither zone present is an error.
func parseZprint(out []byte) (int64, error) {
	found := false
	var best int64
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) < 7 || (f[0] != "data.kalloc.1024" && f[0] != "data_shared.kalloc.1024") {
			continue
		}
		n, err := strconv.ParseInt(f[6], 10, 64)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("zprint: bad in-use count %q for %s", f[6], f[0])
		}
		found = true
		if n > best {
			best = n
		}
	}
	if !found {
		return 0, errors.New("zprint: zone not present")
	}
	return best, nil
}
