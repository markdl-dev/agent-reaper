package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Category is a cleanup category (spec FR-012, FR-016; data-model.md
// Policy.cleanup.category).
type Category string

// Cleanup categories.
const (
	CategoryOrphans    Category = "orphans"
	CategoryBrowsers   Category = "browsers"
	CategoryDevServers Category = "dev-servers"
	CategoryRunaways   Category = "runaways"
)

// AllCategories lists every category in display order.
var AllCategories = []Category{CategoryOrphans, CategoryBrowsers, CategoryDevServers, CategoryRunaways}

// Mode is how far a category may go (data-model.md Policy.cleanup.category.mode).
type Mode string

// Modes, in increasing authority.
const (
	ModeOff    Mode = "off"
	ModeReport Mode = "report"
	ModePlan   Mode = "plan"
	ModeApply  Mode = "apply"
)

var modeRank = map[Mode]int{ModeOff: 0, ModeReport: 1, ModePlan: 2, ModeApply: 3}

// AtLeast reports whether m grants at least min's authority. Unknown modes
// never do.
func (m Mode) AtLeast(min Mode) bool {
	a, okA := modeRank[m]
	b, okB := modeRank[min]
	return okA && okB && a >= b
}

// CategoryPolicy is one category's settings.
type CategoryPolicy struct {
	Mode       Mode `json:"mode"`
	Escalation bool `json:"escalation"`
}

// Cleanup holds the [cleanup] settings (data-model.md Policy.cleanup.*).
type Cleanup struct {
	StabilityWindow   time.Duration               `json:"stability_window"`
	StabilitySamples  int                         `json:"stability_samples"`
	ApplyWindow       time.Duration               `json:"apply_window"`
	ApplySamples      int                         `json:"apply_samples"`
	Wait              time.Duration               `json:"wait"`
	PlanExpiry        time.Duration               `json:"plan_expiry"`
	RunawayRSSMiB     int64                       `json:"runaway_rss_mib"`
	RunawayCPUPercent float64                     `json:"runaway_cpu_percent"`
	RunawayOpenFiles  int                         `json:"runaway_open_files"`
	Categories        map[Category]CategoryPolicy `json:"categories"`
}

// Cleanup bounds (contracts/policy.md).
const (
	MinStabilityWindow  = time.Second
	MaxStabilityWindow  = 10 * time.Minute
	MinStabilitySamples = 2
	MaxStabilitySamples = 10
	MinApplyWindow      = time.Second
	MaxApplyWindow      = 60 * time.Second
	MinApplySamples     = 2
	MaxApplySamples     = 5
	MinWait             = time.Second
	MaxWait             = 120 * time.Second
	MinPlanExpiry       = time.Minute
	MaxPlanExpiry       = 24 * time.Hour
	MinRunawayRSSMiB    = 64
	MaxRunawayRSSMiB    = 1048576
	MinRunawayCPU       = 1.0
	MaxRunawayCPU       = 6400.0
	MinRunawayOpenFiles = 16
	MaxRunawayOpenFiles = 1048576
)

func defaultCleanup() Cleanup {
	c := Cleanup{
		StabilityWindow:   30 * time.Second,
		StabilitySamples:  3,
		ApplyWindow:       5 * time.Second,
		ApplySamples:      2,
		Wait:              10 * time.Second,
		PlanExpiry:        15 * time.Minute,
		RunawayRSSMiB:     4096,
		RunawayCPUPercent: 90,
		RunawayOpenFiles:  4096,
		Categories:        map[Category]CategoryPolicy{},
	}
	for _, cat := range AllCategories {
		c.Categories[cat] = CategoryPolicy{Mode: ModeReport}
	}
	return c
}

// CategoryPolicy returns a category's settings; unknown categories are off.
func (p *Policy) CategoryPolicy(c Category) CategoryPolicy {
	if cp, ok := p.Cleanup.Categories[c]; ok {
		return cp
	}
	return CategoryPolicy{Mode: ModeOff}
}

// StabilitySampleWindow is the sampling window of each stability sample.
func (c Cleanup) StabilitySampleWindow() time.Duration {
	return c.StabilityWindow / time.Duration(c.StabilitySamples)
}

// ApplySampleWindow is the sampling window of each apply-time sample.
func (c Cleanup) ApplySampleWindow() time.Duration {
	return c.ApplyWindow / time.Duration(c.ApplySamples)
}

// CategoryOf maps a member's own role to its category (data-model.md
// Policy (cleanup additions)). A member without a recognised role of its own
// takes its tree's category; non-worker roles have none.
func CategoryOf(role taxonomy.Role, tree Category) (Category, bool) {
	switch role {
	case taxonomy.RoleSubprocess, taxonomy.RoleHelper, taxonomy.RoleMCPServer:
		return CategoryOrphans, true
	case taxonomy.RoleBrowser:
		return CategoryBrowsers, true
	case taxonomy.RoleDevServer:
		return CategoryDevServers, true
	case taxonomy.RoleNone:
		if tree != "" {
			return tree, true
		}
	}
	return "", false
}

type fileRunaway struct {
	RSSMiB     *int64   `toml:"rss_mib"`
	CPUPercent *float64 `toml:"cpu_percent"`
	OpenFiles  *int     `toml:"open_files"`
}

type fileCategory struct {
	Mode       *string `toml:"mode"`
	Escalation *bool   `toml:"escalation"`
}

type fileCleanup struct {
	StabilityWindow  *string                 `toml:"stability_window"`
	StabilitySamples *int                    `toml:"stability_samples"`
	ApplyWindow      *string                 `toml:"apply_window"`
	ApplySamples     *int                    `toml:"apply_samples"`
	Wait             *string                 `toml:"wait"`
	PlanExpiry       *string                 `toml:"plan_expiry"`
	Runaway          fileRunaway             `toml:"runaway"`
	Category         map[string]fileCategory `toml:"category"`
}

func parseDur(v *string, name string, min, max time.Duration, dst *time.Duration) error {
	if v == nil {
		return nil
	}
	d, err := time.ParseDuration(*v)
	if err != nil || d < min || d > max {
		return errf("cleanup.%s must be a duration between %s and %s", name, min, max)
	}
	*dst = d
	return nil
}

func parseInt[T int | int64](v *T, name string, min, max T, dst *T) error {
	if v == nil {
		return nil
	}
	if *v < min || *v > max {
		return errf("cleanup.%s must be between %d and %d", name, min, max)
	}
	*dst = *v
	return nil
}

// applyCleanup validates the [cleanup] section onto p (whose sampling settings
// are already final).
func (p *Policy) applyCleanup(f fileCleanup) error {
	c := defaultCleanup()
	if err := parseDur(f.StabilityWindow, "stability_window", MinStabilityWindow, MaxStabilityWindow, &c.StabilityWindow); err != nil {
		return err
	}
	if err := parseInt(f.StabilitySamples, "stability_samples", MinStabilitySamples, MaxStabilitySamples, &c.StabilitySamples); err != nil {
		return err
	}
	if err := parseDur(f.ApplyWindow, "apply_window", MinApplyWindow, MaxApplyWindow, &c.ApplyWindow); err != nil {
		return err
	}
	if err := parseInt(f.ApplySamples, "apply_samples", MinApplySamples, MaxApplySamples, &c.ApplySamples); err != nil {
		return err
	}
	if err := parseDur(f.Wait, "wait", MinWait, MaxWait, &c.Wait); err != nil {
		return err
	}
	if err := parseDur(f.PlanExpiry, "plan_expiry", MinPlanExpiry, MaxPlanExpiry, &c.PlanExpiry); err != nil {
		return err
	}
	if err := parseInt(f.Runaway.RSSMiB, "runaway.rss_mib", MinRunawayRSSMiB, MaxRunawayRSSMiB, &c.RunawayRSSMiB); err != nil {
		return err
	}
	if v := f.Runaway.CPUPercent; v != nil {
		if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < MinRunawayCPU || *v > MaxRunawayCPU {
			return errf("cleanup.runaway.cpu_percent must be between %g and %g", MinRunawayCPU, MaxRunawayCPU)
		}
		c.RunawayCPUPercent = *v
	}
	if err := parseInt(f.Runaway.OpenFiles, "runaway.open_files", MinRunawayOpenFiles, MaxRunawayOpenFiles, &c.RunawayOpenFiles); err != nil {
		return err
	}
	for name, fc := range f.Category {
		cat := Category(name)
		if !slices.Contains(AllCategories, cat) {
			return errf("cleanup.category: unknown category %q", name)
		}
		cp := c.Categories[cat]
		if fc.Mode != nil {
			m := Mode(*fc.Mode)
			if _, ok := modeRank[m]; !ok {
				return errf("cleanup.category.%s.mode must be one of off, report, plan, apply", name)
			}
			cp.Mode = m
		}
		if fc.Escalation != nil {
			cp.Escalation = *fc.Escalation
		}
		c.Categories[cat] = cp
	}
	if err := CheckWindow(c.StabilitySampleWindow(), p.IdleCPUPercent); err != nil {
		return errf("cleanup.stability_window/stability_samples: %v", err)
	}
	if err := CheckWindow(c.ApplySampleWindow(), p.IdleCPUPercent); err != nil {
		return errf("cleanup.apply_window/apply_samples: %v", err)
	}
	p.Cleanup = c
	return nil
}

// fingerprintDoc is the canonical form hashed by Fingerprint. Every setting
// that affects eligibility or action is included; Source is not.
type fingerprintDoc struct {
	V              int        `json:"v"`
	Version        int        `json:"version"`
	SamplingWindow int64      `json:"sampling_window_ns"`
	IdleCPUPercent float64    `json:"idle_cpu_percent"`
	GracePeriod    int64      `json:"grace_period_ns"`
	Protect        []Rule     `json:"protect"`
	Overrides      []Override `json:"overrides"`
	Cleanup        Cleanup    `json:"cleanup"`
}

// Fingerprint is the lowercase hex SHA-256 of the canonical effective policy
// (research R4). Any change to any setting changes it.
func (p *Policy) Fingerprint() string {
	doc := fingerprintDoc{
		V: 1, Version: p.Version, SamplingWindow: int64(p.SamplingWindow), IdleCPUPercent: p.IdleCPUPercent,
		GracePeriod: int64(p.GracePeriod), Protect: p.Protect, Overrides: p.Overrides, Cleanup: p.Cleanup,
	}
	if doc.Protect == nil {
		doc.Protect = []Rule{}
	}
	if doc.Overrides == nil {
		doc.Overrides = []Override{}
	}
	b, err := json.Marshal(doc) // map keys are sorted by encoding/json
	if err != nil {
		panic("policy: fingerprint: " + err.Error()) // only plain data types; unreachable
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
