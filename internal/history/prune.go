package history

import (
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// PruneResult reports what Prune did.
type PruneResult struct {
	Deleted  []string // segment names removed
	Refused  []string // matching names that failed their checks and were kept
	CapUnmet bool     // the size cap could not be met within the guards
}

// Prune deletes only the tool's own monitoring-history segments that have
// expired under retention, then the oldest sample segments while the sample
// series exceeds capBytes (constitution v1.2.0 Principle I exception; spec
// FR-026, FR-028). It considers only names matching the segment pattern,
// verifies each with fstatat(AT_SYMLINK_NOFOLLOW) as a regular, user-owned,
// mode-0600, singly linked file, and unlinks relative to the opened history
// directory. It never deletes the newest segment of a series, a segment whose
// UTC day ended less than 48 hours ago, or a growth segment because of the
// size cap. At most 64 files are removed per call. This is the only deleting
// code in the monitoring packages (test/lint).
func (s *Store) Prune(now time.Time, retention time.Duration, capBytes int64) (PruneResult, error) {
	var res PruneResult
	segs, err := s.segments(0)
	if err != nil {
		return res, err
	}
	newest := map[byte]string{}
	for _, sg := range segs {
		newest[sg.series] = sg.name // segments are sorted oldest first per series
	}
	type entry struct {
		segment
		size int64
	}
	var live []entry
	var failures []string
	deleted := 0
	remove := func(sg segment) bool {
		if deleted >= maxPruneCalls {
			return false
		}
		var st unix.Stat_t
		if err := unix.Fstatat(int(s.dir.Fd()), sg.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			if !isNotExist(err) {
				failures = append(failures, sg.name+": "+err.Error())
			}
			return false
		}
		if s.checkFile(&st, sg.name) != nil {
			res.Refused = append(res.Refused, sg.name)
			return false
		}
		if err := unix.Unlinkat(int(s.dir.Fd()), sg.name, 0); err != nil {
			if !isNotExist(err) {
				failures = append(failures, sg.name+": "+err.Error())
			}
			return false
		}
		deleted++
		res.Deleted = append(res.Deleted, sg.name)
		return true
	}
	for _, sg := range segs {
		dayEnd := sg.day.Add(24 * time.Hour)
		protected := sg.name == newest[sg.series] || now.Sub(dayEnd) < youngGuard
		if !protected && now.Sub(dayEnd) > retention {
			if remove(sg) {
				continue
			}
		}
		var st unix.Stat_t
		if err := unix.Fstatat(int(s.dir.Fd()), sg.name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			continue
		}
		if s.checkFile(&st, sg.name) != nil {
			if !contains(res.Refused, sg.name) {
				res.Refused = append(res.Refused, sg.name)
			}
			continue
		}
		live = append(live, entry{sg, st.Size})
	}
	var total int64
	for _, e := range live {
		if e.series == SeriesSample {
			total += e.size
		}
	}
	for _, e := range live { // oldest first
		if total <= capBytes {
			break
		}
		if e.series != SeriesSample || e.name == newest[e.series] || now.Sub(e.day.Add(24*time.Hour)) < youngGuard {
			continue
		}
		if remove(e.segment) {
			total -= e.size
		}
	}
	res.CapUnmet = total > capBytes
	if len(failures) > 0 {
		return res, errf("could not prune %s", strings.Join(failures, "; "))
	}
	return res, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
