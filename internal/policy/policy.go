// Package policy holds the built-in protection defaults and loads the
// operator's policy file strictly: anything malformed fails closed.
package policy

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// Bounds (contracts/policy.md).
const (
	MinWindow = 0
	MaxWindow = 10 * time.Second
	MinGrace  = 5 * time.Second
	MaxGrace  = 24 * time.Hour
)

// CPUTimeResolution is the coarsest CPU-time resolution of the collectors
// (macOS ps reports centiseconds; Linux USER_HZ is 100).
const CPUTimeResolution = 10 * time.Millisecond

// MinWindowFor is the shortest sampling window that can resolve idlePercent:
// one resolution tick must not exceed the idle threshold, otherwise a process
// whose counter does not advance would look idle without evidence.
func MinWindowFor(idlePercent float64) time.Duration {
	return time.Duration(float64(CPUTimeResolution) * 100 / idlePercent)
}

// CheckWindow validates a sampling window against the idle threshold; 0
// disables sampling (activity unknown).
func CheckWindow(window time.Duration, idlePercent float64) error {
	if window == 0 {
		return nil
	}
	if min := MinWindowFor(idlePercent); window < min {
		return errf("sampling window %s cannot resolve idle_cpu_percent %.2f; use 0s or at least %s", window, idlePercent, min)
	}
	return nil
}

// Rule adds protection; all non-empty matchers must match.
type Rule struct {
	Name         string `toml:"name"`
	Executable   string `toml:"executable"`
	ServiceLabel string `toml:"service_label"`
	Harness      string `toml:"harness"`
	Role         string `toml:"role"`
	Reason       string `toml:"reason"`
}

// Override removes a built-in protection class, visibly.
type Override struct {
	Name           string `toml:"name" json:"name"`
	UnprotectClass string `toml:"unprotect_class" json:"unprotect_class"`
	Reason         string `toml:"reason" json:"reason"`
}

// Policy is the effective policy (data-model.md Policy).
type Policy struct {
	Version        int
	SamplingWindow time.Duration
	IdleCPUPercent float64
	GracePeriod    time.Duration
	Protect        []Rule
	Overrides      []Override
	Cleanup        Cleanup
	Monitor        Monitor // [monitor]; not part of Fingerprint (F03 FR-043)
	Source         string
}

// Default returns the built-in policy. It contains no host-specific values.
func Default() *Policy {
	return &Policy{
		Version:        1,
		SamplingWindow: time.Second,
		IdleCPUPercent: 1.0,
		GracePeriod:    10 * time.Minute,
		Cleanup:        defaultCleanup(),
		Monitor:        defaultMonitor(),
		Source:         "defaults",
	}
}

// ClassActive reports whether a built-in class still protects (no override).
func (p *Policy) ClassActive(class string) bool {
	for _, o := range p.Overrides {
		if o.UnprotectClass == class {
			return false
		}
	}
	return true
}

// Error is a policy validation or load error (exit code 4).
type Error struct{ Msg string }

func (e *Error) Error() string { return "policy: " + e.Msg }

func errf(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

type fileSampling struct {
	Window         *string  `toml:"window"`
	IdleCPUPercent *float64 `toml:"idle_cpu_percent"`
}

type fileClassify struct {
	GracePeriod *string `toml:"grace_period"`
}

type file struct {
	Version   *int         `toml:"version"`
	Sampling  fileSampling `toml:"sampling"`
	Classify  fileClassify `toml:"classify"`
	Protect   []Rule       `toml:"protect"`
	Overrides []Override   `toml:"override"`
	Cleanup   fileCleanup  `toml:"cleanup"`
	Monitor   fileMonitor  `toml:"monitor"`
}

// Load reads the policy at path. When explicit is false and the file does not
// exist, defaults are returned. Every other problem is an *Error.
func Load(path string, explicit bool) (*Policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !explicit {
			return Default(), nil
		}
		return nil, errf("cannot read %s: %v", path, err)
	}
	p, err := Parse(b)
	if err != nil {
		return nil, errf("%s: %v", path, strings.TrimPrefix(err.Error(), "policy: "))
	}
	p.Source = path
	if home, err := os.UserHomeDir(); err == nil {
		p.ExpandHome(home)
		if err := p.Monitor.checkExpanded(); err != nil {
			return nil, errf("%s: %v", path, strings.TrimPrefix(err.Error(), "policy: "))
		}
	}
	return p, nil
}

// ExpandHome rewrites "~/" executable rules and monitored paths to absolute
// paths so they match the raw paths the collectors use.
func (p *Policy) ExpandHome(home string) {
	base := strings.TrimRight(home, "/") // "" when home is "/"
	expand := func(s string) string {
		if home == "" {
			return s
		}
		if s == "~" {
			if base == "" {
				return "/"
			}
			return base
		}
		if rest, ok := strings.CutPrefix(s, "~/"); ok {
			return base + "/" + rest
		}
		return s
	}
	for i := range p.Protect {
		p.Protect[i].Executable = expand(p.Protect[i].Executable)
	}
	for i := range p.Monitor.Filesystems {
		p.Monitor.Filesystems[i].Path = expand(p.Monitor.Filesystems[i].Path)
	}
	for i := range p.Monitor.Loss {
		p.Monitor.Loss[i].Path = expand(p.Monitor.Loss[i].Path)
	}
	for i := range p.Monitor.Growth {
		p.Monitor.Growth[i].Path = expand(p.Monitor.Growth[i].Path)
	}
}

// Parse validates policy TOML strictly.
func Parse(b []byte) (*Policy, error) {
	var f file
	md, err := toml.Decode(string(b), &f)
	if err != nil {
		return nil, errf("invalid TOML: %v", err)
	}
	// Different table spellings can also overwrite the entire loss list.
	var monitorKey, lossKey string
	for _, key := range md.Keys() {
		if len(key) < 2 || !strings.EqualFold(key[0], "monitor") || !strings.EqualFold(key[1], "loss") {
			continue
		}
		if lossKey != "" && (monitorKey != key[0] || lossKey != key[1]) {
			return nil, errf("ambiguous monitor.loss tables")
		}
		monitorKey, lossKey = key[0], key[1]
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return nil, errf("unknown setting(s): %s", strings.Join(keys, ", "))
	}
	p := Default()
	if f.Version == nil || *f.Version != 1 {
		return nil, errf("version = 1 is required")
	}
	if f.Sampling.Window != nil {
		d, err := time.ParseDuration(*f.Sampling.Window)
		if err != nil || d < MinWindow || d > MaxWindow {
			return nil, errf("sampling.window must be a duration between 0s and %s", MaxWindow)
		}
		p.SamplingWindow = d
	}
	if f.Sampling.IdleCPUPercent != nil {
		v := *f.Sampling.IdleCPUPercent
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > 100 {
			return nil, errf("sampling.idle_cpu_percent must be greater than 0 and at most 100")
		}
		p.IdleCPUPercent = v
	}
	if err := CheckWindow(p.SamplingWindow, p.IdleCPUPercent); err != nil {
		return nil, err
	}
	if err := p.applyCleanup(f.Cleanup); err != nil {
		return nil, err
	}
	if err := p.applyMonitor(f.Monitor); err != nil {
		return nil, err
	}
	if f.Classify.GracePeriod != nil {
		d, err := time.ParseDuration(*f.Classify.GracePeriod)
		if err != nil || d < MinGrace || d > MaxGrace {
			return nil, errf("classify.grace_period must be a duration between %s and %s", MinGrace, MaxGrace)
		}
		p.GracePeriod = d
	}
	names := map[string]bool{}
	for i, r := range f.Protect {
		if r.Name == "" || r.Reason == "" {
			return nil, errf("protect[%d]: name and reason are required", i)
		}
		if names[r.Name] {
			return nil, errf("protect[%d]: duplicate name %q", i, r.Name)
		}
		names[r.Name] = true
		if r.Executable == "" && r.ServiceLabel == "" && r.Harness == "" && r.Role == "" {
			return nil, errf("protect %q: at least one of executable, service_label, harness, role is required", r.Name)
		}
		if strings.ContainsAny(r.Executable+r.ServiceLabel, "*?[") {
			return nil, errf("protect %q: wildcards are not supported", r.Name)
		}
		if r.Harness != "" && !slices.Contains(taxonomy.AllHarnesses, taxonomy.Harness(r.Harness)) {
			return nil, errf("protect %q: unknown harness %q", r.Name, r.Harness)
		}
		if r.Role != "" && !slices.Contains(taxonomy.AllRoles, taxonomy.Role(r.Role)) {
			return nil, errf("protect %q: unknown role %q", r.Name, r.Role)
		}
	}
	p.Protect = f.Protect
	for i, o := range f.Overrides {
		if o.Name == "" || o.Reason == "" || o.UnprotectClass == "" {
			return nil, errf("override[%d]: name, unprotect_class and reason are required", i)
		}
		if !slices.Contains(taxonomy.BuiltinClasses, o.UnprotectClass) {
			return nil, errf("override %q: unknown class %q", o.Name, o.UnprotectClass)
		}
		if taxonomy.NonOverridable[o.UnprotectClass] {
			return nil, errf("override %q: class %q cannot be overridden", o.Name, o.UnprotectClass)
		}
	}
	p.Overrides = f.Overrides
	return p, nil
}
