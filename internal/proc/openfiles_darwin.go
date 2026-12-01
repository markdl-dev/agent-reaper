//go:build darwin

package proc

import (
	"context"
	"strconv"
	"strings"
)

// OpenFiles counts open file descriptors of pids through the trusted read-only
// helper /usr/sbin/lsof (fixed argv, timeout). There is no public pure-Go API
// for another process's descriptor count on macOS (research R2). Pids missing
// from the result, or every pid when the helper fails, are unobservable.
func OpenFiles(ctx context.Context, pids []int) map[int]int {
	if len(pids) == 0 {
		return map[int]int{}
	}
	list := make([]string, len(pids))
	for i, p := range pids {
		list[i] = strconv.Itoa(p)
	}
	// lsof exits 1 when some pids have no open files it can list; its output
	// for the others is still valid.
	// Output is counted as it streams: a process leaking descriptors cannot
	// make this read buffer unbounded output.
	c := newLsofCounter()
	if err := runHelperStream(ctx, "lsof", 1, c, "-n", "-P", "-w", "-F", "f", "-p", strings.Join(list, ",")); err != nil {
		return map[int]int{}
	}
	got := c.flush()
	want := map[int]bool{}
	for _, p := range pids {
		want[p] = true
	}
	for p := range got {
		if !want[p] {
			delete(got, p)
		}
	}
	return got
}
