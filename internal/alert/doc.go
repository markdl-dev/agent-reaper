// Package alert evaluates alert tiers with hysteresis, cooldown suppression
// and staleness over (previous state, observations). It is pure: no I/O
// (spec 003, FR-017…FR-023).
package alert
