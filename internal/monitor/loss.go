package monitor

import (
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

const lossWindow = 15 * time.Minute
const lossLimit = 2 << 30

// ExceedsLossLimit applies the same strict threshold to live and stored crossings.
func ExceedsLossLimit(lost uint64) bool { return lost > lossLimit }

// LossScope contains only a policy category, opaque root identity and a
// complete allocation. A failed walk has neither a size nor an identity.
type LossScope struct {
	Root   string `json:"-"` // Physical root for timeline aliases only.
	Kind   string `json:"kind"`
	Stamp  string `json:"stamp,omitempty"`
	Device uint64 `json:"device,omitempty"`
	Bytes  *int64 `json:"bytes,omitempty"`
	Gap    string `json:"gap,omitempty"`
}

// G reads only the original kinds. Include the policy kind in the
// stamp so comparisons break on reclassification, even after rollback.
func (x LossScope) forHistory() LossScope {
	if x.Kind == "temp" || x.Kind == "worktree" {
		if x.Bytes != nil && defRe.MatchString(x.Stamp) {
			x.Stamp = GrowthDef(x.Stamp, x.Kind)
		}
		x.Kind = "directory"
	}
	return x
}

func validLoss(r Record) bool {
	if gap := r.LossMaxGap; gap != nil && (*gap < 10*time.Second || *gap > time.Hour) {
		return false
	}
	if r.LossClaims != nil {
		if r.LossMaxGap == nil || len(r.LossClaims) == 0 || len(r.LossClaims) > len(r.Sample.Filesystems) {
			return false
		}
		devices := lossVolumes(r.Sample)
		seen := make(map[string]bool)
		for _, c := range r.LossClaims {
			if _, ok := devices[c.Device]; !ok || seen[c.ID] || !lossID.MatchString(c.ID) {
				return false
			}
			delete(devices, c.Device)
			seen[c.ID] = true
		}
	}
	if len(r.LossScopes) > policy.MaxLossTargets {
		return false
	}
	for _, x := range r.LossScopes {
		if !policy.ValidHistoryLossKind(x.Kind) {
			return false
		}
		if x.Bytes == nil {
			if x.Device != 0 || x.Stamp != "" {
				return false
			}
			switch x.Gap {
			case "incomplete", "timeout", "budget_exhausted", "disabled_after_timeout":
			default:
				return false
			}
		} else if *x.Bytes < 0 || !defRe.MatchString(x.Stamp) || x.Device == 0 || x.Gap != "" {
			return false
		}
	}
	return true
}

type LossChange struct {
	Scope int    `json:"scope"`
	Kind  string `json:"kind"`
	Delta int64  `json:"allocated_delta_bytes"`
}

// A claim identifies the recorder handoff for one crossing. It never
// substitutes for the sample evidence used to suppress repeats.
type LossClaim struct {
	Device uint64 `json:"device"`
	ID     string `json:"alert_id"`
}

var lossID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type LossReport struct {
	ID             string       `json:"alert_id"`
	Device         uint64       `json:"device"`
	Start          time.Time    `json:"start"`
	End            time.Time    `json:"end"`
	Lost           uint64       `json:"lost_bytes"`
	SwapDelta      *int64       `json:"host_swap_used_delta_bytes"`
	Changes        []LossChange `json:"directory_changes"`
	CreditScope    int          `json:"estimated_scope,omitempty"`
	Unattributed   uint64       `json:"unattributed_bytes"`
	AgentMatches   int          `json:"matching_agent_identities"`
	Gaps           []string     `json:"gaps"`
	Interpretation string       `json:"interpretation"`
	Advice         string       `json:"advice"`
}

func byteReading(v Value) bool {
	return v.OK() && v.Num >= 0 && v.Num <= 1<<53 && math.Trunc(v.Num) == v.Num
}

// Older records may omit exact counts. They remain readable for pressure.
func validExactBytes(v Value, exact exactBytes) bool {
	return exact == 0 || exact >= 1<<53 && v.OK() && float64(exact) == v.Num
}

func knownBytes(v Value, exact exactBytes) bool {
	return validExactBytes(v, exact) && (exact != 0 || byteReading(v) && v.Num < 1<<53)
}

func availableBytes(f Filesystem) uint64 {
	if f.ExactAvailable != 0 {
		return uint64(f.ExactAvailable)
	}
	return uint64(f.Available.Num)
}

func comparableVolume(f Filesystem) bool {
	// Free has no exact field. Compare the rounded readings even when
	// the loss calculation itself needs exact counts.
	return f.Device != 0 && f.Key != "" && knownBytes(f.Available, f.ExactAvailable) &&
		knownBytes(f.Total, f.ExactTotal) && f.ExactTotal >= f.ExactAvailable &&
		f.Free.OK() && math.Trunc(f.Free.Num) == f.Free.Num &&
		f.Available.Num <= f.Free.Num && f.Free.Num <= f.Total.Num
}

func sameVolume(x, f Filesystem) bool {
	return x.Key == f.Key && x.Total.Num == f.Total.Num && x.ExactTotal == f.ExactTotal
}

// Use the first readable target per device. Aliases can be sampled at
// slightly different times. Never splice different target keys together.
func lossVolumes(s Sample) map[uint64]Filesystem {
	if !validFilesystemKeys(s.Filesystems) {
		return nil
	}
	out := map[uint64]Filesystem{}
	for _, f := range s.Filesystems {
		if _, exists := out[f.Device]; !exists && comparableVolume(f) {
			out[f.Device] = f
		}
	}
	return out
}

func freshLossSample(a Sample, next time.Time, s Sample, p alert.Params) bool {
	prev := alert.State{Time: a.Time, Boot: a.Boot, Interval: a.recordInterval}
	return a.Time.Before(next) && s.Time.Sub(a.Time) <= lossWindow && a.Platform == s.Platform &&
		!alert.IsStale(p, prev, alert.Clock{Now: next, Boot: s.Boot})
}

// History is sorted oldest first. Check the preceding record before
// consuming the newest member of a tie in a backward scan.
func tiedLossTime(hist []Sample, i int) bool {
	return i > 0 && hist[i-1].Time.Equal(hist[i].Time)
}

// Report missing coverage even when there is no crossing to explain.
func lossGaps(s Sample, hist []Sample, p alert.Params) []string {
	var gaps []string
	var old map[uint64]Filesystem
	switch {
	case len(hist) == 0:
		gaps = append(gaps, "no recorded baseline")
	case tiedLossTime(hist, len(hist)-1):
		gaps = append(gaps, "ambiguous baseline: duplicate sample timestamp")
	case !freshLossSample(hist[len(hist)-1], s.Time, s, p):
		gaps = append(gaps, "previous sample stale or from a different boot or platform")
	default:
		old = lossVolumes(hist[len(hist)-1])
	}
	seen := map[uint64]bool{}
	for i, f := range s.Filesystems {
		if !comparableVolume(f) {
			gaps = append(gaps, fmt.Sprintf("filesystem %d lacks a usable identity or reading", i+1))
			continue
		}
		if old == nil || seen[f.Device] {
			continue
		}
		seen[f.Device] = true
		if x, ok := old[f.Device]; !ok || !sameVolume(x, f) {
			gaps = append(gaps, fmt.Sprintf("device %d lacks a comparable baseline", f.Device))
		}
	}
	for i, x := range s.LossScopes {
		if x.Gap != "" {
			gaps = append(gaps, fmt.Sprintf("scope %d (%s) %s", i+1, x.Kind, x.Gap))
		}
	}
	return gaps
}

type lossPeak struct {
	index int
	lost  uint64
}

func lossCrossings(s Sample, hist []Sample, p alert.Params) map[uint64]lossPeak {
	current := lossVolumes(s)
	peaks := make(map[uint64]lossPeak)
	// Once continuity breaks, retain any newer peak but stop looking back
	// for that device. Equal peaks keep the shorter evidence interval.
	next := s.Time
	for i := len(hist) - 1; i >= 0 && len(current) > 0; i-- {
		a := hist[i]
		if tiedLossTime(hist, i) || !freshLossSample(a, next, s, p) {
			break
		}
		old := lossVolumes(a)
		for dev, f := range current {
			x, ok := old[dev]
			if !ok || !sameVolume(x, f) {
				delete(current, dev)
				continue
			}
			base, end := availableBytes(x), availableBytes(f)
			if base <= end {
				continue
			}
			if lost := base - end; ExceedsLossLimit(lost) && lost > peaks[dev].lost {
				peaks[dev] = lossPeak{i, lost}
			}
		}
		next = a.Time
	}
	return peaks
}

// A repeat must qualify under both policies. The smaller gap enforces
// both bounds while IsStale still accounts for each preceding interval.
func previousLoss(hist []Sample, p alert.Params) map[uint64]lossPeak {
	last := len(hist) - 1
	gap := hist[last].recordMaxGap
	if gap == 0 {
		return nil
	}
	p.MaxGap = min(p.MaxGap, gap)
	return lossCrossings(hist[last], hist[:last], p)
}

func rapidLoss(s Sample, hist []Sample, p alert.Params) []LossReport {
	if len(hist) == 0 || s.Boot == "" {
		return nil
	}
	current := lossCrossings(s, hist, p)
	if len(current) == 0 {
		return nil
	}
	previous := previousLoss(hist, p)
	var reports []LossReport
	for _, f := range s.Filesystems {
		top, ok := current[f.Device]
		if !ok || !comparableVolume(f) {
			continue
		}
		delete(current, f.Device)
		if _, active := previous[f.Device]; !active {
			reports = append(reports, explainLoss(hist[top.index:], s, f.Device, top.lost))
		}
	}
	return reports
}

// A single endpoint delta says nothing about how long a rise lasted.
func describeRise(label string, base, end int64, middle []Sample, read func(Sample) (int64, bool)) string {
	rose, sustained := false, len(middle) > 0
	for _, s := range middle {
		n, ok := read(s)
		if !ok {
			return " " + label + " persistence is unknown."
		}
		rose = rose || n > base
		sustained = sustained && n > base
	}
	switch {
	case rose && end <= base:
		return " " + label + " rose temporarily and returned to or below baseline."
	case sustained && end > base:
		return " " + label + " growth persisted at every reading after baseline."
	default:
		return " " + label + " persistence is unknown."
	}
}

// Scan the whole interval even when describeRise stops at the first gap.
// Report each walk failure per kind and each other reason once per slot.
func intermediateGaps(a, b Sample, middle []Sample) []string {
	type failure struct {
		index        int
		kind, reason string
	}
	seen := make(map[failure]bool)
	var gaps []string
	add := func(i int, kind, reason string) {
		key := failure{i, kind, reason}
		if seen[key] {
			return
		}
		seen[key] = true
		if kind != "" {
			kind = " (" + kind + ")"
		}
		gaps = append(gaps, fmt.Sprintf("scope %d%s intermediate %s", i+1, kind, reason))
	}
	slots := max(len(a.LossScopes), len(b.LossScopes))
	// Compare successive observations per slot. Failed walks still supply
	// a kind, but only complete walks can replace the last identity.
	lastKind := make(map[int]string)
	kindChanged := make(map[int]bool)
	lastComplete := make(map[int]LossScope)
	compare := func(i int, x LossScope, final bool) {
		label := x.Kind
		if final {
			x = x.forHistory()
		}
		kind, complete := lastKind[i], lastComplete[i]
		// Endpoint pairs alone are handled by explainLoss.
		if !final && i < len(a.LossScopes) {
			if kind == "" {
				kind = a.LossScopes[i].Kind
			}
			if complete.Bytes == nil {
				complete = a.LossScopes[i]
			}
		}
		if !kindChanged[i] && kind != "" && kind != x.Kind {
			kindChanged[i] = true
			gaps = append(gaps, fmt.Sprintf("scope %d intermediate kind changed from %s to %s", i+1, kind, label))
		}
		lastKind[i] = x.Kind
		if x.Bytes == nil {
			return
		}
		if complete.Bytes != nil {
			if complete.Stamp != x.Stamp {
				add(i, "", "identity changed")
			}
			if complete.Device != x.Device {
				add(i, "", "device changed")
			}
		}
		lastComplete[i] = x
	}
	swapMissing := false
	for _, s := range middle {
		if !swapMissing && !byteReading(s.Swap.Used) {
			swapMissing = true
			gaps = append(gaps, "intermediate host swap use unavailable")
		}
		for i := len(s.LossScopes); i < slots; i++ {
			add(i, "", "missing")
		}
		for i, x := range s.LossScopes {
			if x.Gap != "" {
				add(i, x.Kind, x.Gap)
			} else if x.Bytes == nil {
				add(i, "", "missing")
			}
			if i >= slots {
				add(i, "", "only")
			}
			compare(i, x, false)
		}
	}
	for i, x := range b.LossScopes {
		compare(i, x, true)
	}
	return gaps
}

func explainLoss(history []Sample, b Sample, dev, lost uint64) LossReport {
	a, middle := history[0], history[1:]
	r := LossReport{
		Device: dev, Start: a.Time, End: b.Time, Lost: lost, Unattributed: lost,
		Changes: []LossChange{}, Gaps: []string{},
		Interpretation: "Future persistence is unknown. The readings cannot identify a writer. Scope kinds are operator labels. Host swap use has no volume mapping and is excluded from the estimate.",
		Advice:         "Recheck available space after active work finishes. Review growing directories with their owners and use supported cache controls only after confirming the data is disposable. Leave swap files alone.",
	}
	if byteReading(a.Swap.Used) && byteReading(b.Swap.Used) {
		delta := int64(b.Swap.Used.Num) - int64(a.Swap.Used.Num)
		r.SwapDelta = &delta
		r.Interpretation += describeRise("Host swap use", int64(a.Swap.Used.Num), int64(b.Swap.Used.Num), middle, func(s Sample) (int64, bool) {
			return int64(s.Swap.Used.Num), byteReading(s.Swap.Used)
		})
	} else {
		r.Gaps = append(r.Gaps, "host swap use unavailable")
	}
	if len(b.LossScopes) == 0 {
		r.Gaps = append(r.Gaps, "no directory scopes sampled")
	}
	if len(a.LossScopes) != len(b.LossScopes) {
		r.Gaps = append(r.Gaps, "directory scope list changed")
	}
	for i, y := range a.LossScopes {
		if y.Bytes == nil {
			r.Gaps = append(r.Gaps, fmt.Sprintf("scope %d (%s) baseline %s", i+1, y.Kind, y.Gap))
		}
	}
	r.Gaps = append(r.Gaps, intermediateGaps(a, b, middle)...)
	var largest int64
	for i, x := range b.LossScopes {
		if x.Bytes == nil {
			r.Gaps = append(r.Gaps, fmt.Sprintf("scope %d (%s) current %s", i+1, x.Kind, x.Gap))
		}
		if i >= len(a.LossScopes) {
			r.Gaps = append(r.Gaps, fmt.Sprintf("scope %d (%s) missing at baseline", i+1, x.Kind))
			continue
		}
		y := a.LossScopes[i]
		// Compare v1 stamps and keep the current policy label for output.
		recorded := x.forHistory()
		if recorded.Kind != y.Kind {
			r.Gaps = append(r.Gaps, fmt.Sprintf("scope %d changed from %s to %s", i+1, y.Kind, x.Kind))
			continue
		}
		if x.Bytes == nil || y.Bytes == nil {
			continue
		}
		if recorded.Stamp != y.Stamp || x.Device != dev || y.Device != dev {
			gap := fmt.Sprintf("scope %d changed or on another device", i+1)
			if y.Kind != x.Kind {
				gap += fmt.Sprintf(" (baseline %s, current %s)", y.Kind, x.Kind)
			}
			r.Gaps = append(r.Gaps, gap)
			continue
		}
		delta := *x.Bytes - *y.Bytes
		r.Changes = append(r.Changes, LossChange{i + 1, x.Kind, delta})
		r.Interpretation += describeRise(fmt.Sprintf("Scope %d", i+1), *y.Bytes, *x.Bytes, middle, func(s Sample) (int64, bool) {
			if i >= len(s.LossScopes) {
				return 0, false
			}
			z := s.LossScopes[i]
			if z.Bytes == nil || z.Kind != recorded.Kind || z.Stamp != recorded.Stamp || z.Device != dev {
				return 0, false
			}
			return *z.Bytes, true
		})
		if delta > largest {
			largest = delta
			r.CreditScope = i + 1
		}
	}
	if largest > 0 {
		r.Interpretation += " Only the largest increase offsets loss because scopes may overlap."
		r.Unattributed -= min(lost, uint64(largest))
		if uint64(largest) > lost {
			r.Gaps = append(r.Gaps, "allocation growth exceeds net loss. Other changes or shared blocks may affect the estimate")
		}
	}
	r.AgentMatches = matchingAgents(a.Agents, b.Agents)
	if r.AgentMatches == 0 {
		r.Gaps = append(r.Gaps, "no matching sampled agent identities")
	}
	return r
}

func matchingAgents(a, b *AgentView) int {
	if a == nil || b == nil || a.Avail != Avail || b.Avail != Avail {
		return 0
	}
	before, after := lossHarnesses(a), lossHarnesses(b)
	matches := 0
	for id, harness := range before {
		if harness != "" && after[id] == harness {
			matches++
		}
	}
	return matches
}

func lossHarnesses(v *AgentView) map[AgentIdentity]string {
	seen := make(map[AgentIdentity]string)
	for _, e := range v.Entries {
		id := e.Identity
		if id.PID <= 0 || id.StartUS <= 0 || !defRe.MatchString(id.ExeHash) {
			continue
		}
		if prior, ok := seen[id]; ok && prior != e.Harness {
			// Keep conflicts marked even if a later entry repeats a harness.
			seen[id] = ""
		} else {
			seen[id] = e.Harness
		}
	}
	return seen
}

// LossReadings shares the rapid-loss comparator's identity and alias rules.
func LossReadings(s Sample) []Filesystem {
	byDevice := lossVolumes(s)
	var out []Filesystem
	for _, f := range s.Filesystems {
		if v, ok := byDevice[f.Device]; ok {
			out = append(out, v)
			delete(byDevice, f.Device)
		}
	}
	return out
}
