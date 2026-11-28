//go:build linux

package proc

import "context"

// OpenFiles counts /proc/<pid>/fd entries; unreadable pids are unobservable.
func OpenFiles(_ context.Context, pids []int) map[int]int { return procOpenFiles("/proc", pids) }
