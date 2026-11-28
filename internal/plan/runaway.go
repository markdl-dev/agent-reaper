package plan

import "context"

// RunawayCandidate is a busy tree root over a runaway threshold in every
// stability sample (spec FR-013). Increment A task T028 implements detection.
type RunawayCandidate struct {
	PID          int           `json:"pid"`
	Name         string        `json:"name"`
	Measurements []Measurement `json:"measurements"`
	Selected     bool          `json:"selected"`
}

func (b *Builder) countRunawayFiles(context.Context, sample) map[int]int { return nil }

func (e *evaluation) considerRunaways() {}
