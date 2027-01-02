package policy

import (
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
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
	// Growth targets are measured by watch only (FR-031, FR-032). There are
	// no default targets.
	GrowthInterval time.Duration
	GrowthTimeout  time.Duration
	Growers        int
	Growth         []GrowthTarget
	// Loss scopes are optional watch-only measurements at sample cadence.
	Loss []LossTarget
	// OpenClaw is the optional loopback health probe; nil means no probe and
	// no network access at all (FR-033).
	OpenClaw *OpenClaw

	nonDefault []string
}

// GrowthTarget is a configured directory whose growth is measured
// (data-model.md GrowthTarget).
type GrowthTarget struct {
	Label     string // GrowthTarget.label: unique, [A-Za-z0-9._-]{1,64}
	Path      string // GrowthTarget.path: absolute (after ExpandHome), cleaned
	Pattern   string // GrowthTarget.pattern: one path component, "*" only wildcard; "" = none
	AlertSize int64  // GrowthTarget.alert_size: bytes
}

// OpenClaw is the validated loopback probe (FR-034). URL is the canonical,
// credential-free address: http, 127.0.0.1 or [::1], an explicit port and
// /healthz or /readyz.
type OpenClaw struct {
	URL     string
	Timeout time.Duration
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
		GrowthInterval: 6 * time.Hour,
		GrowthTimeout:  time.Minute,
		Growers:        3,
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

const MaxLossTargets = 8

type LossTarget struct {
	Path string `toml:"path"`
	Kind string `toml:"kind"`
}

func ValidLossKind(k string) bool {
	return k == "temp" || k == "worktree" || ValidHistoryLossKind(k)
}

// ValidHistoryLossKind is the closed v1 monitoring history vocabulary.
func ValidHistoryLossKind(k string) bool {
	switch k {
	case "directory", "cache", "build", "emulator", "project", "agent":
		return true
	}
	return false
}

type fileGrowth struct {
	Label    *string  `toml:"label"`
	Path     *string  `toml:"path"`
	Pattern  *string  `toml:"pattern"`
	AlertGiB *float64 `toml:"alert_gib"`
}

type fileOpenClaw struct {
	HealthURL *string `toml:"health_url"`
	Timeout   *string `toml:"timeout"`
}

type fileMonitor struct {
	Interval       *string             `toml:"interval"`
	SampleBudget   *string             `toml:"sample_budget"`
	Retention      *string             `toml:"retention"`
	HistoryCapMiB  *int64              `toml:"history_cap_mib"`
	RateWindow     *string             `toml:"rate_window"`
	ClearSamples   *int                `toml:"clear_samples"`
	RecoveryMargin *float64            `toml:"recovery_margin"`
	Cooldown       *string             `toml:"cooldown"`
	Persistence    *string             `toml:"persistence"`
	MaxGap         *string             `toml:"max_gap"`
	Top            *int                `toml:"top"`
	FDCap          *int                `toml:"fd_cap"`
	GrowthInterval *string             `toml:"growth_interval"`
	GrowthTimeout  *string             `toml:"growth_timeout"`
	Growers        *int                `toml:"growers"`
	Thresholds     fileThresholds      `toml:"thresholds"`
	Filesystem     []fileFilesystem    `toml:"filesystem"`
	Loss           []map[string]string `toml:"loss"`
	Growth         []fileGrowth        `toml:"growth"`
	OpenClaw       *fileOpenClaw       `toml:"openclaw"`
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
	mp.dur(f.GrowthInterval, "growth_interval", time.Hour, 168*time.Hour, &m.GrowthInterval)
	mp.dur(f.GrowthTimeout, "growth_timeout", time.Second, 15*time.Minute, &m.GrowthTimeout)
	mp.integer(f.Growers, "growers", 1, 20, &m.Growers)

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
	if len(f.Loss) > MaxLossTargets {
		return errf("monitor.loss allows at most %d targets", MaxLossTargets)
	}
	// Preserve TOML spellings until each target has exactly one path and
	// one kind. Struct decoding folds case and can overwrite either field.
	for i, fields := range f.Loss {
		what := fmt.Sprintf("monitor.loss[%d]", i+1)
		var g LossTarget
		for key, value := range fields {
			switch {
			case strings.EqualFold(key, "path"):
				g.Path = value
			case strings.EqualFold(key, "kind"):
				g.Kind = value
			default:
				return errf("%s: unknown setting", what)
			}
		}
		if len(fields) != 2 || g.Path == "" || g.Kind == "" {
			return errf("%s: expected exactly one path and one kind", what)
		}
		if !ValidLossKind(g.Kind) {
			return errf("%s: expected directory, cache, build, emulator, project, agent, temp or worktree", what)
		}
		path, err := monitorPath(g.Path, what)
		if err != nil {
			return err
		}
		m.Loss = append(m.Loss, LossTarget{Path: path, Kind: g.Kind})
		mp.nd = append(mp.nd, what+"="+g.Kind)
	}
	labels := map[string]bool{}
	for i, fg := range f.Growth {
		g, err := growthTarget(fg, i)
		if err != nil {
			return err
		}
		if labels[g.Label] {
			return errf("monitor.growth[%d]: duplicate label %s", i, g.Label)
		}
		labels[g.Label] = true
		m.Growth = append(m.Growth, g)
		desc := fmt.Sprintf("growth=%s path=%s", g.Label, g.Path)
		if g.Pattern != "" {
			desc += " pattern=" + g.Pattern
		}
		mp.nd = append(mp.nd, desc+fmt.Sprintf(" alert_size=%d", g.AlertSize))
	}
	if len(m.Growth) > 0 && m.Retention < 2*m.GrowthInterval {
		// The latest measurement's baseline is the previous one, which is up
		// to 2 × growth_interval old when the next replaces it; shorter
		// retention would prune it and lose the growth reading.
		return errf("monitor.retention (%s) must be at least twice monitor.growth_interval (%s) when growth targets are configured",
			m.Retention, m.GrowthInterval)
	}
	if f.OpenClaw != nil {
		oc, err := openClaw(*f.OpenClaw)
		if err != nil {
			return err
		}
		m.OpenClaw = &oc
		mp.nd = append(mp.nd, fmt.Sprintf("openclaw=%s timeout=%s", oc.URL, oc.Timeout))
	}
	m.nonDefault = mp.nd
	p.Monitor = m
	return nil
}

var growthLabel = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Bounds of GrowthTarget.alert_size, in GiB (contracts/policy.md).
const (
	minAlertGiB     = 0.001
	maxAlertGiB     = 102400
	defaultAlertGiB = 5
)

// growthTarget validates one [[monitor.growth]] entry (data-model.md
// GrowthTarget.label, .path, .pattern and .alert_size).
func growthTarget(fg fileGrowth, i int) (GrowthTarget, error) {
	what := fmt.Sprintf("monitor.growth[%d]", i)
	if fg.Label == nil || !growthLabel.MatchString(*fg.Label) {
		return GrowthTarget{}, errf("%s: label must match [A-Za-z0-9._-]{1,64}", what)
	}
	raw := ""
	if fg.Path != nil {
		raw = *fg.Path
	}
	p, err := monitorPath(raw, what)
	if err != nil {
		return GrowthTarget{}, err
	}
	g := GrowthTarget{Label: *fg.Label, Path: p, AlertSize: defaultAlertGiB << 30}
	if fg.Pattern != nil {
		if err := checkPattern(*fg.Pattern); err != nil {
			return GrowthTarget{}, errf("%s: pattern %v", what, err)
		}
		g.Pattern = *fg.Pattern
	}
	if fg.AlertGiB != nil {
		v := *fg.AlertGiB
		if math.IsNaN(v) || v < minAlertGiB || v > maxAlertGiB {
			return GrowthTarget{}, errf("%s: alert_gib must be between %g and %d", what, minAlertGiB, maxAlertGiB)
		}
		g.AlertSize = int64(v * (1 << 30))
	}
	return g, nil
}

// checkPattern accepts a single path component in which "*" is the only
// wildcard (FR-031, research R10).
func checkPattern(p string) error {
	switch {
	case p == "" || p == "." || p == "..":
		return fmt.Errorf("must name one path component")
	case strings.ContainsAny(p, "/"):
		return fmt.Errorf("must be a single path component (no /)")
	case strings.ContainsAny(p, "?[\\"):
		return fmt.Errorf("supports only the * wildcard (?, [ and \\ are not allowed)")
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return fmt.Errorf("must not contain control characters")
	}
	return nil
}

// Probe paths and timeout bounds (FR-034, FR-035).
const (
	minProbeTimeout     = 100 * time.Millisecond
	maxProbeTimeout     = 10 * time.Second
	defaultProbeTimeout = 2 * time.Second
)

var (
	loopback4 = netip.MustParseAddr("127.0.0.1")
	loopback6 = netip.MustParseAddr("::1")
)

// openClaw validates the probe address with parsing only (net/url,
// net/netip): no name is ever resolved. Errors name the scheme, host, port
// and path, never userinfo, a query or the raw input (FR-034).
func openClaw(f fileOpenClaw) (OpenClaw, error) {
	const what = "monitor.openclaw.health_url"
	if f.HealthURL == nil {
		return OpenClaw{}, errf("%s is required when [monitor.openclaw] is present", what)
	}
	u, err := url.Parse(*f.HealthURL)
	if err != nil {
		// url.Parse errors quote the input, which may hold credentials.
		return OpenClaw{}, errf("%s is not a valid URL", what)
	}
	safe := u.Scheme + "://" + u.Host + u.EscapedPath() // u.Host excludes userinfo
	switch {
	case u.User != nil:
		return OpenClaw{}, errf("%s must not contain credentials (%s)", what, safe)
	case u.Scheme != "http" || !strings.HasPrefix(*f.HealthURL, "http://"):
		return OpenClaw{}, errf("%s must use plain http (%s)", what, safe)
	case u.Opaque != "":
		return OpenClaw{}, errf("%s must be an absolute http URL", what)
	case u.RawQuery != "" || u.ForceQuery:
		return OpenClaw{}, errf("%s must not contain a query (%s)", what, safe)
	case u.Fragment != "" || strings.Contains(*f.HealthURL, "#"):
		return OpenClaw{}, errf("%s must not contain a fragment (%s)", what, safe)
	}
	host, port := u.Hostname(), u.Port()
	n, err := strconv.Atoi(port)
	if port == "" || err != nil || n < 1 || n > 65535 {
		return OpenClaw{}, errf("%s must name an explicit port from 1 to 65535 (%s)", what, safe)
	}
	// Only these exact spellings: another spelling of a loopback address
	// (0:0:0:0:0:0:0:1, a zone, a mapped address) is rejected, not normalized.
	var addr netip.Addr
	switch host {
	case "127.0.0.1", "localhost": // localhost is the IPv4 loopback, never resolved
		addr = loopback4
	case "::1":
		addr = loopback6
	default:
		return OpenClaw{}, errf("%s host must be 127.0.0.1, [::1] or localhost (%s)", what, safe)
	}
	if u.EscapedPath() != u.Path || (u.Path != "/healthz" && u.Path != "/readyz") {
		return OpenClaw{}, errf("%s path must be exactly /healthz or /readyz (%s)", what, safe)
	}
	oc := OpenClaw{URL: "http://" + netip.AddrPortFrom(addr, uint16(n)).String() + u.Path, Timeout: defaultProbeTimeout}
	if f.Timeout != nil {
		d, err := time.ParseDuration(*f.Timeout)
		if err != nil || d < minProbeTimeout || d > maxProbeTimeout {
			return OpenClaw{}, errf("monitor.openclaw.timeout must be a duration between %s and %s", minProbeTimeout, maxProbeTimeout)
		}
		oc.Timeout = d
	}
	return oc, nil
}
