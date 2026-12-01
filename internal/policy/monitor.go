package policy

import (
	"fmt"
	"math"
	"path"
	"strings"
	"time"
)

// Monitor holds the [monitor] section (specs/003-resource-monitoring
// contracts/policy.md). It is not part of Fingerprint: monitoring affects
// neither eligibility nor action (spec FR-043).
type Monitor struct {
	Interval       time.Duration
	SampleBudget   time.Duration
	Retention      time.Duration
	HistoryCap     int64 // bytes
	RateWindow     time.Duration
	ClearSamples   int
	RecoveryMargin float64
	Cooldown       time.Duration
	Persistence    time.Duration
	MaxGap         time.Duration
	// Top is the length of each agent top list; FDCap is the most agent
	// processes whose open files are counted per sample (FR-013, FR-014).
	Top        int
	FDCap      int
	Thresholds Thresholds
	// Filesystems are monitored in addition to the home directory's.
	Filesystems []MonitorFilesystem

	nonDefault []string
}

// Thresholds are the host alert thresholds (spec FR-018).
type Thresholds struct {
	LoadPerCPUWarning       float64
	LoadPerCPUCritical      float64
	MemoryAvailableWarning  float64
	MemoryAvailableCritical float64
	MemoryCompressedShare   float64
	SwapUsedShare           float64
	WiredShareWarning       float64
	FSFreeWarning           float64
	FSFreeCritical          float64
	TimeToFullWarning       time.Duration
	TimeToFullCritical      time.Duration
	OpenFilesWarning        float64
	OpenFilesCritical       float64
	// Optional kernel-zone thresholds (count, and count per hour); no alert
	// unless configured (FR-009).
	KernelZoneCountWarning *float64
	KernelZoneRateWarning  *float64
}

// MonitorFilesystem is an extra monitored filesystem with optional absolute
// thresholds.
type MonitorFilesystem struct {
	Path              string
	FreeBytesWarning  *int64
	FreeBytesCritical *int64
	FillRateWarning   *int64 // bytes per hour
}

// NonDefault lists the effective non-default monitoring settings as
// "key=value" (shown by status, FR-043).
func (m Monitor) NonDefault() []string { return m.nonDefault }

// Bounds for absolute per-filesystem thresholds (contracts/policy.md).
const (
	MinAbsBytes = 1 << 20
	MaxAbsBytes = 1 << 53
)

// checkExpanded rejects monitored filesystems that become the same path
// after "~" expansion (aliases would merge thresholds without validation).
// One entry may name the home directory itself; it applies to the implicit
// home target.
func (m Monitor) checkExpanded() error {
	seen := map[string]bool{}
	for i, f := range m.Filesystems {
		if seen[f.Path] {
			return errf("monitor.filesystem[%d]: %s names the same path as an earlier entry", i, f.Path)
		}
		seen[f.Path] = true
	}
	return nil
}

func defaultMonitor() Monitor {
	return Monitor{
		Interval:       time.Minute,
		SampleBudget:   10 * time.Second,
		Retention:      336 * time.Hour,
		HistoryCap:     64 << 20,
		RateWindow:     time.Hour,
		ClearSamples:   2,
		RecoveryMargin: 0.10,
		Cooldown:       time.Hour,
		Persistence:    15 * time.Minute,
		MaxGap:         5 * time.Minute,
		Top:            5,
		FDCap:          100,
		Thresholds: Thresholds{
			LoadPerCPUWarning: 2.0, LoadPerCPUCritical: 4.0,
			MemoryAvailableWarning: 0.10, MemoryAvailableCritical: 0.05, MemoryCompressedShare: 0.50,
			SwapUsedShare: 0.50, WiredShareWarning: 0.50,
			FSFreeWarning: 0.15, FSFreeCritical: 0.05,
			TimeToFullWarning: 24 * time.Hour, TimeToFullCritical: 6 * time.Hour,
			OpenFilesWarning: 0.80, OpenFilesCritical: 0.95,
		},
	}
}

type fileThresholds struct {
	LoadPerCPUWarning       *float64 `toml:"load_per_cpu_warning"`
	LoadPerCPUCritical      *float64 `toml:"load_per_cpu_critical"`
	MemoryAvailableWarning  *float64 `toml:"memory_available_warning"`
	MemoryAvailableCritical *float64 `toml:"memory_available_critical"`
	MemoryCompressedShare   *float64 `toml:"memory_compressed_share"`
	SwapUsedShare           *float64 `toml:"swap_used_share"`
	WiredShareWarning       *float64 `toml:"wired_share_warning"`
	FSFreeWarning           *float64 `toml:"fs_free_warning"`
	FSFreeCritical          *float64 `toml:"fs_free_critical"`
	TimeToFullWarning       *string  `toml:"time_to_full_warning"`
	TimeToFullCritical      *string  `toml:"time_to_full_critical"`
	OpenFilesWarning        *float64 `toml:"open_files_warning"`
	OpenFilesCritical       *float64 `toml:"open_files_critical"`
	KernelZoneCountWarning  *float64 `toml:"kernel_zone_count_warning"`
	KernelZoneRateWarning   *float64 `toml:"kernel_zone_rate_warning"`
}

type fileFilesystem struct {
	Path              *string `toml:"path"`
	FreeBytesWarning  *int64  `toml:"free_bytes_warning"`
	FreeBytesCritical *int64  `toml:"free_bytes_critical"`
	FillRateWarning   *int64  `toml:"fill_rate_warning"`
}

type fileMonitor struct {
	Interval       *string          `toml:"interval"`
	SampleBudget   *string          `toml:"sample_budget"`
	Retention      *string          `toml:"retention"`
	HistoryCapMiB  *int64           `toml:"history_cap_mib"`
	RateWindow     *string          `toml:"rate_window"`
	ClearSamples   *int             `toml:"clear_samples"`
	RecoveryMargin *float64         `toml:"recovery_margin"`
	Cooldown       *string          `toml:"cooldown"`
	Persistence    *string          `toml:"persistence"`
	MaxGap         *string          `toml:"max_gap"`
	Top            *int             `toml:"top"`
	FDCap          *int             `toml:"fd_cap"`
	Thresholds     fileThresholds   `toml:"thresholds"`
	Filesystem     []fileFilesystem `toml:"filesystem"`
}

// monParser validates [monitor] values and records the non-default ones.
type monParser struct {
	nd  []string
	err error
}

func (mp *monParser) dur(v *string, key string, min, max time.Duration, dst *time.Duration) {
	if v == nil || mp.err != nil {
		return
	}
	d, err := time.ParseDuration(*v)
	if err != nil || d < min || d > max {
		mp.err = errf("monitor.%s must be a duration between %s and %s", key, min, max)
		return
	}
	if d != *dst {
		mp.nd = append(mp.nd, fmt.Sprintf("%s=%s", key, d))
	}
	*dst = d
}

func (mp *monParser) num(v *float64, key string, min, max float64, dst *float64) {
	if v == nil || mp.err != nil {
		return
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < min || *v > max {
		mp.err = errf("monitor.%s must be between %g and %g", key, min, max)
		return
	}
	if *v != *dst {
		mp.nd = append(mp.nd, fmt.Sprintf("%s=%g", key, *v))
	}
	*dst = *v
}

func (mp *monParser) integer(v *int, key string, min, max int, dst *int) {
	if v == nil || mp.err != nil {
		return
	}
	if *v < min || *v > max {
		mp.err = errf("monitor.%s must be between %d and %d", key, min, max)
		return
	}
	if *v != *dst {
		mp.nd = append(mp.nd, fmt.Sprintf("%s=%d", key, *v))
	}
	*dst = *v
}

func (mp *monParser) check(ok bool, format string, a ...any) {
	if mp.err == nil && !ok {
		mp.err = errf(format, a...)
	}
}

// monitorPath validates an absolute or "~/" path without ".." components.
func monitorPath(raw, what string) (string, error) {
	if raw == "" {
		return "", errf("%s: path is required", what)
	}
	if !strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "~/") {
		return "", errf("%s: path must be absolute or start with ~/", what)
	}
	for _, c := range strings.Split(raw, "/") {
		if c == ".." {
			return "", errf("%s: path must not contain ..", what)
		}
	}
	if rest, ok := strings.CutPrefix(raw, "~/"); ok {
		cleaned := path.Clean("/" + rest)
		if cleaned == "/" {
			return "~", nil
		}
		return "~" + cleaned, nil
	}
	return path.Clean(raw), nil
}

func (p *Policy) applyMonitor(f fileMonitor) error {
	m := defaultMonitor()
	mp := &monParser{}
	mp.dur(f.Interval, "interval", 10*time.Second, time.Hour, &m.Interval)
	mp.dur(f.SampleBudget, "sample_budget", 2*time.Second, time.Minute, &m.SampleBudget)
	mp.dur(f.Retention, "retention", 48*time.Hour, 2160*time.Hour, &m.Retention)
	if f.HistoryCapMiB != nil && mp.err == nil {
		v := *f.HistoryCapMiB
		mp.check(v >= 1 && v <= 1024, "monitor.history_cap_mib must be between 1 and 1024")
		if mp.err == nil && v<<20 != m.HistoryCap {
			mp.nd = append(mp.nd, fmt.Sprintf("history_cap_mib=%d", v))
		}
		m.HistoryCap = v << 20
	}
	mp.dur(f.RateWindow, "rate_window", 5*time.Minute, 24*time.Hour, &m.RateWindow)
	mp.integer(f.ClearSamples, "clear_samples", 1, 10, &m.ClearSamples)
	mp.num(f.RecoveryMargin, "recovery_margin", 0, 0.5, &m.RecoveryMargin)
	mp.dur(f.Cooldown, "cooldown", 0, 24*time.Hour, &m.Cooldown)
	mp.dur(f.Persistence, "persistence", time.Minute, 24*time.Hour, &m.Persistence)
	mp.dur(f.MaxGap, "max_gap", 10*time.Second, time.Hour, &m.MaxGap)
	mp.check(m.MaxGap <= m.Persistence, "monitor.max_gap must not exceed monitor.persistence")
	mp.integer(f.Top, "top", 1, 50, &m.Top)
	mp.integer(f.FDCap, "fd_cap", 0, 1000, &m.FDCap)

	th, ft := &m.Thresholds, f.Thresholds
	mp.num(ft.LoadPerCPUWarning, "load_per_cpu_warning", 0.1, 64, &th.LoadPerCPUWarning)
	mp.num(ft.LoadPerCPUCritical, "load_per_cpu_critical", 0.1, 64, &th.LoadPerCPUCritical)
	mp.check(th.LoadPerCPUWarning < th.LoadPerCPUCritical, "monitor.thresholds: load_per_cpu_warning must be below load_per_cpu_critical")
	mp.num(ft.MemoryAvailableWarning, "memory_available_warning", 0, 1, &th.MemoryAvailableWarning)
	mp.num(ft.MemoryAvailableCritical, "memory_available_critical", 0, 1, &th.MemoryAvailableCritical)
	mp.check(th.MemoryAvailableCritical < th.MemoryAvailableWarning, "monitor.thresholds: memory_available_critical must be below memory_available_warning")
	mp.num(ft.MemoryCompressedShare, "memory_compressed_share", 0, 1, &th.MemoryCompressedShare)
	mp.num(ft.SwapUsedShare, "swap_used_share", 0, 4, &th.SwapUsedShare)
	mp.num(ft.WiredShareWarning, "wired_share_warning", 0, 1, &th.WiredShareWarning)
	mp.num(ft.FSFreeWarning, "fs_free_warning", 0, 1, &th.FSFreeWarning)
	mp.num(ft.FSFreeCritical, "fs_free_critical", 0, 1, &th.FSFreeCritical)
	mp.check(th.FSFreeCritical < th.FSFreeWarning, "monitor.thresholds: fs_free_critical must be below fs_free_warning")
	mp.dur(ft.TimeToFullWarning, "time_to_full_warning", time.Minute, 720*time.Hour, &th.TimeToFullWarning)
	mp.dur(ft.TimeToFullCritical, "time_to_full_critical", time.Minute, 720*time.Hour, &th.TimeToFullCritical)
	mp.check(th.TimeToFullCritical < th.TimeToFullWarning, "monitor.thresholds: time_to_full_critical must be below time_to_full_warning")
	mp.num(ft.OpenFilesWarning, "open_files_warning", 0, 1, &th.OpenFilesWarning)
	mp.num(ft.OpenFilesCritical, "open_files_critical", 0, 1, &th.OpenFilesCritical)
	mp.check(th.OpenFilesWarning < th.OpenFilesCritical, "monitor.thresholds: open_files_warning must be below open_files_critical")
	for _, kv := range []struct {
		key string
		v   *float64
		dst **float64
	}{{"kernel_zone_count_warning", ft.KernelZoneCountWarning, &th.KernelZoneCountWarning}, {"kernel_zone_rate_warning", ft.KernelZoneRateWarning, &th.KernelZoneRateWarning}} {
		if kv.v == nil || mp.err != nil {
			continue
		}
		if math.IsNaN(*kv.v) || math.IsInf(*kv.v, 0) || *kv.v < 1 || *kv.v > 1<<53 {
			mp.err = errf("monitor.thresholds.%s must be between 1 and 2^53", kv.key)
			continue
		}
		v := *kv.v
		*kv.dst = &v
		mp.nd = append(mp.nd, fmt.Sprintf("%s=%g", kv.key, v))
	}
	if mp.err != nil {
		return mp.err
	}

	seen := map[string]bool{}
	for i, ff := range f.Filesystem {
		what := fmt.Sprintf("monitor.filesystem[%d]", i)
		raw := ""
		if ff.Path != nil {
			raw = *ff.Path
		}
		path, err := monitorPath(raw, what)
		if err != nil {
			return err
		}
		if seen[path] {
			return errf("%s: duplicate path", what)
		}
		seen[path] = true
		for _, v := range []*int64{ff.FreeBytesWarning, ff.FreeBytesCritical, ff.FillRateWarning} {
			if v != nil && (*v < MinAbsBytes || *v > MaxAbsBytes) {
				return errf("%s: absolute thresholds must be between %d and %d bytes", what, int64(MinAbsBytes), int64(MaxAbsBytes))
			}
		}
		if ff.FreeBytesWarning != nil && ff.FreeBytesCritical != nil && *ff.FreeBytesCritical >= *ff.FreeBytesWarning {
			return errf("%s: free_bytes_critical must be below free_bytes_warning", what)
		}
		m.Filesystems = append(m.Filesystems, MonitorFilesystem{Path: path, FreeBytesWarning: ff.FreeBytesWarning,
			FreeBytesCritical: ff.FreeBytesCritical, FillRateWarning: ff.FillRateWarning})
		desc := "filesystem=" + path
		for _, kv := range []struct {
			k string
			v *int64
		}{{"free_bytes_warning", ff.FreeBytesWarning}, {"free_bytes_critical", ff.FreeBytesCritical}, {"fill_rate_warning", ff.FillRateWarning}} {
			if kv.v != nil {
				desc += fmt.Sprintf(" %s=%d", kv.k, *kv.v)
			}
		}
		mp.nd = append(mp.nd, desc)
	}
	m.nonDefault = mp.nd
	p.Monitor = m
	return nil
}
