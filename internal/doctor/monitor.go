package doctor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// MonitorHelpers are the read-only monitoring helpers (darwin).
var MonitorHelpers = []string{"vm_stat", "iostat", "zprint"}

// monitorCapabilities reports which host metrics are available, the
// monitoring helpers and the monitoring history (spec 003 FR-042). It writes
// nothing: history is opened read-only and never created.
func monitorCapabilities(ctx context.Context, pr Probes, add func(string, string, string), stateDir string) {
	growthCapabilities(pr, add)
	if pr.ProbeAddress == "" {
		add("monitor-probe", Available, "not configured (no network access)")
	} else {
		add("monitor-probe", Available, fmt.Sprintf("configured %s (timeout %s); not contacted by doctor", pr.ProbeAddress, pr.ProbeTimeout))
	}
	if pr.MonitorSample != nil {
		s := pr.MonitorSample(ctx)
		var missing []string
		if s.Boot == "" {
			missing = append(missing, "boot")
			add("monitor-metric:boot", Unavailable, "boot identity unavailable: watch cannot record history")
		}
		for _, m := range s.Metrics() {
			switch m.Value.Avail {
			case monitor.Unavailable:
				missing = append(missing, m.Name)
				add("monitor-metric:"+m.Name, Unavailable, m.Value.Reason)
			case monitor.NotApplicable:
				add("monitor-metric:"+m.Name, Unavailable, "not applicable: "+m.Value.Reason)
			}
		}
		if len(missing) == 0 {
			add("monitor-metrics", Available, fmt.Sprintf("all host metrics readable on %s", s.Platform))
		} else {
			add("monitor-metrics", Partial, "unavailable: "+strings.Join(missing, ", "))
		}
	}
	if pr.GOOS == "darwin" {
		for _, h := range MonitorHelpers {
			tp, ok := proc.TrustedHelper(h)
			switch {
			case !ok:
				add("monitor-helper:"+h, Unavailable, "not allowlisted")
			default:
				if _, err := pr.Stat(tp); err != nil {
					add("monitor-helper:"+h, Unavailable, tp+" missing: monitoring never falls back to PATH")
				} else {
					add("monitor-helper:"+h, Available, tp+" (fixed path, read-only)")
				}
			}
		}
	}
	if stateDir == "" {
		add("monitor-history", Unavailable, "no state directory")
		return
	}
	if _, err := os.Lstat(stateDir); err == nil {
		// Only a state directory that passes the same validation watch and
		// status use is probed.
		if _, err := state.Open(stateDir, false); err != nil {
			add("monitor-history", Unavailable, "state directory unusable: "+err.Error())
			return
		}
	}
	st, err := history.Open(stateDir)
	switch {
	case errors.Is(err, history.ErrAbsent):
		add("monitor-history", Available, "no history recorded yet; `agent-reaper watch` records it")
	case err != nil:
		add("monitor-history", Unavailable, err.Error())
	default:
		defer st.Close()
		bad, err := st.Verify()
		switch {
		case err != nil:
			add("monitor-history", Unavailable, err.Error())
		case len(bad) > 0:
			add("monitor-history", Unavailable, "history segments failed their checks (watch will not record): "+strings.Join(bad, ", "))
		default:
			now := time.Now()
			window := pr.HistoryWindow
			if window <= 0 {
				window = 2 * time.Hour
			}
			// The same horizon watch reads, and the same future cutoff status uses.
			v := monitor.LoadHistory(st, now.Add(-window), now)
			if !v.Available {
				add("monitor-history", Unavailable, "history unreadable (watch will not record): "+v.Reason)
				return
			}
			if v.Damaged+v.Skipped > 0 {
				add("monitor-history", Unavailable, fmt.Sprintf("%d damaged or invalid record(s) in recent history (watch will not record until the damaged segment is inspected or removed)", v.Damaged+v.Skipped))
				return
			}
			add("monitor-history", Available, "history directory and segments present and private: "+st.Path())
		}
	}
}

// growthCapabilities reports each growth target's path as it is now: an
// existing directory (measurable) or not. It only lstats the root and never
// walks or follows anything (spec 003 contracts/cli.md monitor-growth).
func growthCapabilities(pr Probes, add func(string, string, string)) {
	if len(pr.Growth) == 0 {
		add("monitor-growth", Available, "no growth targets configured")
		return
	}
	bad := 0
	for _, g := range pr.Growth {
		name := "monitor-growth:" + g.Label
		fi, err := os.Lstat(g.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			add(name, Unavailable, "path does not exist (measured as absent)")
		case err != nil:
			add(name, Unavailable, "path cannot be inspected: "+errReason(err))
		case fi.Mode()&fs.ModeSymlink != 0:
			add(name, Unavailable, "path is a symbolic link (never followed; measured as error)")
		case !fi.IsDir():
			add(name, Unavailable, "path is not a directory (measured as error)")
		default:
			add(name, Available, "existing directory; watch measures it every growth_interval")
			continue
		}
		bad++
	}
	if bad == 0 {
		add("monitor-growth", Available, fmt.Sprintf("%d target(s) configured, all existing directories", len(pr.Growth)))
	} else {
		add("monitor-growth", Partial, fmt.Sprintf("%d target(s) configured, %d not measurable now", len(pr.Growth), bad))
	}
}

// errReason is an error's cause without the path it names.
func errReason(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
