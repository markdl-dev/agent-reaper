package alert

// Direction is how a rule's value relates to severity (data-model.md
// AlertRule.direction).
type Direction int

// Rule directions. Compound rules are evaluated by the caller into
// Conditions with each component's margin applied.
const (
	Higher Direction = iota
	Lower
	Categorical
	Compound
)

// Rule is a numeric threshold rule. Higher-is-worse thresholds are
// inclusive (value >= threshold); lower-is-worse thresholds are strict
// (value < threshold), matching spec FR-018. A nil threshold disables that
// tier.
type Rule struct {
	Direction Direction
	Warning   *float64
	Critical  *float64
	Margin    float64 // recovery margin as a fraction of the threshold
}

// Conditions are a sample's evaluated conditions for one subject.
type Conditions struct {
	Warn      bool // the warning condition holds
	Crit      bool // the critical condition holds
	WarnClear bool // the value meets the recovery condition for warning
	CritClear bool // the value meets the recovery condition for critical
}

// Eval evaluates a numeric value against the rule (FR-020).
func (r Rule) Eval(v float64) Conditions {
	var c Conditions
	worse := func(th float64) bool {
		if r.Direction == Lower {
			return v < th
		}
		return v >= th
	}
	cleared := func(th float64) bool {
		m := r.Margin * th
		if r.Direction == Lower {
			return v > th+m
		}
		return v < th-m
	}
	c.WarnClear, c.CritClear = true, true
	if r.Warning != nil {
		c.Warn = worse(*r.Warning)
		c.WarnClear = cleared(*r.Warning)
	}
	if r.Critical != nil {
		c.Crit = worse(*r.Critical)
		c.CritClear = cleared(*r.Critical)
		if c.Crit {
			c.Warn = true
		}
	}
	if !c.CritClear {
		c.WarnClear = false
	}
	return c
}

// Level is a categorical severity (for example the kernel memory-pressure
// level, gateway health or a runaway flag).
type Level int

// Categorical levels.
const (
	LevelNormal Level = iota
	LevelWarning
	LevelCritical
)

// Category evaluates a categorical level: a tier recovers as soon as the
// category is better than the tier's trigger (FR-020).
func Category(l Level) Conditions {
	return Conditions{
		Warn:      l >= LevelWarning,
		Crit:      l >= LevelCritical,
		WarnClear: l < LevelWarning,
		CritClear: l < LevelCritical,
	}
}
