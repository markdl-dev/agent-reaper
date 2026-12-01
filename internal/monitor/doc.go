// Package monitor collects read-only host resource samples and derives rates
// from recorded history (spec 003, FR-005…FR-016). It never signals a process
// other than its own timed-out helpers, never writes outside the state
// directory, and makes no network connection except the configured loopback
// probe (FR-001…FR-004).
package monitor
