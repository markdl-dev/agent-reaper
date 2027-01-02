package hygiene

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"golang.org/x/sys/unix"
)

const (
	MaxSweepEntries = 10000
	MaxSweepDepth   = 64
	MaxSweepBudget  = time.Minute
)

type Limits struct {
	Pressure       string
	Entries, Depth int
	Budget         time.Duration
	BelowBytes     int64
}

func (l Limits) Valid() bool {
	return (l.Pressure == "" || (l.BelowBytes == 0 && (l.Pressure == "warning" || l.Pressure == "critical"))) &&
		l.Entries > 0 && l.Entries <= MaxSweepEntries &&
		l.Depth > 0 && l.Depth <= MaxSweepDepth &&
		l.Budget > 0 && l.Budget <= MaxSweepBudget && l.BelowBytes >= 0
}

type Snapshot struct {
	Roots    []Inventory `json:"roots"`
	TimedOut bool        `json:"timed_out"`
}
type Item struct {
	ID          string      `json:"id"`
	Group       string      `json:"group"`
	Logical     int64       `json:"logical_bytes"`
	Allocated   int64       `json:"allocated_bytes"`
	Attribution Attribution `json:"attribution"`
}
type Inventory struct {
	excluded      []FileID
	device, mount uint64

	Tier          string           `json:"provisional_free_tier,omitempty"`
	Identity      string           `json:"identity"`
	At            time.Time        `json:"at"` // root scan completion
	CapacityAt    time.Time        `json:"capacity_at,omitzero"`
	Total         int64            `json:"capacity_bytes"`
	Used          int64            `json:"used_bytes"`
	Available     int64            `json:"available_bytes"`
	CapacityKnown bool             `json:"capacity_known"`
	Complete      bool             `json:"complete"`
	Gaps          map[string]int   `json:"gaps,omitempty"`
	Entries       int              `json:"entries"`
	Files         int              `json:"files"`
	Logical       int64            `json:"logical_bytes"`
	Allocated     int64            `json:"allocated_bytes"`
	Groups        map[string]int64 `json:"group_allocated_bytes,omitempty"`
	Largest       []Item           `json:"largest,omitempty"`
	Advice        string           `json:"recommendation"`
}

func (r *Inventory) gap(reason string) {
	r.Complete = false
	if r.Gaps == nil {
		r.Gaps = make(map[string]int)
	}
	r.Gaps[reason]++
}

// Sweep returns on budget expiry even if a filesystem syscall stalls.
// A timed-out caller must stop polling, so workers never pile up.
func Sweep(parent context.Context, roots []string, l Limits) Snapshot {
	s, _ := sweep(parent, roots, l, nil, false)
	return s
}

type rootKey struct {
	id    string
	mount uint64
}

// ReviewRoot keeps the preview inode allocated until the caller closes it.
type ReviewRoot struct {
	file interface {
		Stat() (os.FileInfo, error)
		Fd() uintptr
		Close() error
	}
	path string
	key  rootKey
}

// Close gives the directory a short grace period after review. A stalled
// filesystem can finish closing after the caller has stopped waiting.
func (p *ReviewRoot) Close() error {
	done := make(chan error, 1)
	go func() { done <- p.file.Close() }()
	select {
	case err := <-done:
		return err
	case <-time.After(100 * time.Millisecond):
		return context.DeadlineExceeded
	}
}

// BeginReview returns a pin only for a complete preview. The caller must close it.
func BeginReview(ctx context.Context, path string, l Limits) (Snapshot, *ReviewRoot) {
	return sweep(ctx, []string{path}, l, nil, true)
}

func (p *ReviewRoot) Remeasure(ctx context.Context, l Limits) Snapshot {
	l.Pressure = ""
	l.BelowBytes = 0
	s, _ := sweep(ctx, []string{p.path}, l, p, false)
	return s
}

func sweep(parent context.Context, roots []string, l Limits, expected *ReviewRoot, review bool) (Snapshot, *ReviewRoot) {
	if !l.Valid() || len(roots) == 0 || len(roots) > 16 {
		return Snapshot{Roots: []Inventory{{Gaps: map[string]int{"invalid_scope": 1}}}}, nil
	}
	ctx, cancel := context.WithTimeout(parent, l.Budget)
	defer cancel()
	// Transfer ownership only if the caller is still waiting.
	type result struct {
		s   Snapshot
		pin *ReviewRoot
	}
	done := make(chan result)
	go func() {
		var s Snapshot
		var pin *ReviewRoot
		if review {
			pin = &ReviewRoot{path: roots[0]}
		}
		ops := sweepFS{openat: unix.Openat, fstatfs: unix.Fstatfs, statChild: statChild}
		left := l.Entries
		for _, root := range roots {
			if ctx.Err() != nil {
				return
			}
			r := ops.inventory(ctx, root, l, &left, expected, pin)
			r.At = time.Now().UTC()
			r.Attribute(nil)
			r.Advice = recommend(r)
			s.Roots = append(s.Roots, r)
		}
		if pin != nil && pin.file == nil {
			pin = nil
		}
		select {
		case done <- result{s, pin}:
		case <-ctx.Done():
			if pin != nil {
				pin.file.Close()
			}
		}
	}()
	select {
	case res := <-done:
		if ctx.Err() == nil {
			return res.s, res.pin
		}
		if res.pin != nil {
			// Cancellation won during handoff. The scan budget is spent.
			go res.pin.file.Close()
		}
	case <-ctx.Done():
	}
	s := Snapshot{TimedOut: true}
	for range roots {
		s.Roots = append(s.Roots, Inventory{Gaps: map[string]int{"timeout_or_cancel": 1}, Advice: "stop and retry with narrower scope"})
	}
	return s, nil
}

const directoryFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK

// FileID never leaves the sampler. No path or file content is captured.
type FileID struct{ Device, Inode uint64 }

// A zero At records presence only. Otherwise At is the lower bound
// of the metadata observation, even if the stat call stalled.
type FileObservation struct {
	Bytes int64
	At    time.Time
}

func fileID(st unix.Stat_t) FileID { return FileID{uint64(st.Dev), st.Ino} }

// Sightings belongs to one walk. The sampler can read the IDs even
// while the worker is stuck in a syscall and still owns its file map.
type Sightings struct {
	mu  sync.Mutex
	ids []FileID
}

func (s *Sightings) add(ctx context.Context, id FileID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	deadline, limited := ctx.Deadline()
	if ctx.Err() == nil && (!limited || time.Now().Before(deadline)) {
		s.ids = append(s.ids, id)
	}
}

// Presence returns a detached snapshot without allocation or timing evidence.
func (s *Sightings) Presence() map[FileID]FileObservation {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ids) == 0 {
		return nil
	}
	files := make(map[FileID]FileObservation, len(s.ids))
	for _, id := range s.ids {
		files[id] = FileObservation{}
	}
	return files
}

// WatchInventory runs synchronously so the caller owns the worker until
// even a stalled system call has returned. Never nest a timed-out Sweep.
// Pass fresh Sightings for timeline detail or nil for totals alone.
func WatchInventory(ctx context.Context, path string, entries int, exclude []FileID, detail *Sightings) (Inventory, map[FileID]FileObservation) {
	ops := sweepFS{openat: unix.Openat, fstatfs: unix.Fstatfs, statChild: statChild, exclude: exclude}
	if detail != nil {
		ops.sightings = detail
		ops.files = make(map[FileID]FileObservation)
	}
	r := ops.inventory(ctx, path, Limits{Depth: 16}, &entries, nil, nil)
	return r, ops.files
}

type sweepFS struct {
	sightings *Sightings
	files     map[FileID]FileObservation
	exclude   []FileID
	fstatfs   func(int, *unix.Statfs_t) error
	openat    func(int, string, int, uint32) (int, error)
	statChild func(context.Context, int, string, *unix.Stat_t) error
}

// Pin every ancestor, including those above an explicitly supplied root.
func (ops sweepFS) openRoot(ctx context.Context, path string) (int, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || len(path) > 4096 {
		return -1, unix.EINVAL
	}
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	fd, err := unix.Open("/", directoryFlags, 0)
	if err != nil {
		return fd, err
	}
	remaining := path[1:]
	for {
		if err := ctx.Err(); err != nil {
			unix.Close(fd)
			return -1, err
		}
		if len(ops.exclude) > 0 {
			var st unix.Stat_t
			if unix.Fstat(fd, &st) != nil || slices.Contains(ops.exclude, fileID(st)) {
				unix.Close(fd)
				return -1, unix.EACCES
			}
		}
		if remaining == "" {
			return fd, nil
		}
		part, rest, _ := strings.Cut(remaining, "/")
		next, e := ops.openat(fd, part, directoryFlags, 0)
		unix.Close(fd)
		if e != nil {
			return -1, e
		}
		fd, remaining = next, rest
	}
}

func identity(st unix.Stat_t) string { return fmt.Sprintf("%x-%x", uint64(st.Dev), st.Ino) }

func rootGroup(path string) string {
	kind := "ordinary-or-unknown"
	for i, part := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		kind = group(kind, part, i == 0)
		if kind == "protected" {
			break
		}
	}
	return kind
}

func (ops sweepFS) inventory(ctx context.Context, path string, l Limits, left *int, expected, pin *ReviewRoot) Inventory {
	var r Inventory
	// A stalled syscall can return successfully after the caller has left.
	// Stop before starting another lookup or handing off a review descriptor.
	canceled := func() bool {
		if ctx.Err() == nil {
			return false
		}
		r.gap("timeout_or_cancel")
		return true
	}
	kind := rootGroup(path)
	if kind == "protected" {
		r.gap("protected")
		return r
	}
	fd, err := ops.openRoot(ctx, path)
	if err != nil {
		r.gap("root_unavailable")
		return r
	}
	f := os.NewFile(uintptr(fd), "root")
	defer func() {
		if pin == nil || pin.file == nil {
			f.Close()
		}
	}()
	var st unix.Stat_t
	var fs unix.Statfs_t
	if canceled() {
		return r
	}
	if unix.Fstat(fd, &st) != nil {
		r.gap("identity")
		return r
	}
	if canceled() {
		return r
	}
	mount, err := mountID(fd, st)
	if err != nil {
		r.gap("mount")
		return r
	}
	if canceled() {
		return r
	}
	key := rootKey{identity(st), mount}
	if expected != nil {
		// The preview descriptor must still be live after reopening the
		// path. From here the new descriptor pins the validated object.
		if _, err := expected.file.Stat(); err != nil || key != expected.key {
			r.gap("changed")
			return r
		}
	}
	r.Identity = key.id
	r.device, r.mount = uint64(st.Dev), mount
	if canceled() {
		return r
	}
	err = ops.fstatfs(fd, &fs)
	if canceled() {
		return r
	}
	if err != nil || !r.setCapacity(fs) {
		r.gap("capacity")
		return r
	}
	if !r.trigger(l) {
		r.gap("threshold_not_met")
		return r
	}
	if canceled() {
		return r
	}
	// Exercise the same mount guard as a child lookup even when the root
	// is empty. On Linux this requires openat2 with RESOLVE_NO_XDEV.
	if err := ops.statChild(ctx, fd, ".", &unix.Stat_t{}); err != nil {
		r.gap("mount")
		return r
	}
	if canceled() {
		return r
	}
	r.Complete = true
	r.Groups = make(map[string]int64)
	w := walk{sightings: ops.sightings, files: ops.files, exclude: ops.exclude, statChild: ops.statChild, ctx: ctx, left: left, seen: make(map[string]bool), report: &r}
	w.dir(f, st, l.Depth, kind, path == "/")
	// Directory enumeration order must not change the coverage stamp.
	slices.SortFunc(r.excluded, func(a, b FileID) int {
		return cmp.Or(cmp.Compare(a.Device, b.Device), cmp.Compare(a.Inode, b.Inode))
	})
	if canceled() {
		return r
	}
	// A rename or replacement must invalidate comparisons.
	check, err := ops.openRoot(ctx, path)
	if err != nil {
		r.gap("changed")
	} else {
		defer unix.Close(check)
		if unix.Fstat(check, &st) != nil || identity(st) != r.Identity {
			r.gap("changed")
		} else if canceled() {
			return r
		} else if m, err := mountID(check, st); err != nil || m != key.mount {
			r.gap("changed")
		}
	}
	if canceled() {
		return r
	}
	if pin != nil && r.Complete {
		pin.file, pin.key = f, key
	}
	return r
}

func (r *Inventory) childError(err error) {
	if err == unix.EXDEV {
		r.gap("mount")
	} else {
		r.gap("unreadable")
	}
}

type walk struct {
	sightings *Sightings
	files     map[FileID]FileObservation
	exclude   []FileID
	statChild func(context.Context, int, string, *unix.Stat_t) error
	ctx       context.Context
	left      *int
	seen      map[string]bool
	report    *Inventory
}

func group(parent, name string, atRoot bool) string {
	switch strings.ToLower(name) {
	case ".git", ".trash", "backups.backupdb", ".timemachine":
		return "protected"
	case "proc", "sys", "dev":
		if atRoot {
			return "protected"
		}
	case ".claude", ".codex", ".openclaw", ".hermes":
		return "agent-hint"
	case ".cache", "caches", "node_modules", "target", "build":
		return "cache-or-build-hint"
	}
	return parent
}

func (w *walk) dir(f *os.File, base unix.Stat_t, depth int, kind string, atRoot bool) {
	r := w.report
	fd := int(f.Fd())
	id := identity(base)
	if w.seen[id] {
		r.gap("alias")
		return
	}
	w.seen[id] = true
	for w.ctx.Err() == nil {
		// Even checking for EOF can consume another name. Record the
		// shared limit once per root as recursive calls unwind.
		if *w.left <= 0 {
			if r.Gaps["entries"] == 0 {
				r.gap("entries")
			}
			return
		}
		names, err := f.Readdirnames(1)
		if w.ctx.Err() != nil {
			return
		}
		if err == io.EOF {
			break
		}
		if err != nil || len(names) != 1 {
			r.gap("unreadable")
			return
		}
		*w.left--
		r.Entries++
		name := names[0]
		var st unix.Stat_t
		var observed time.Time
		if w.files != nil {
			observed = time.Now().UTC()
		}
		if err := w.statChild(w.ctx, fd, name, &st); err != nil {
			r.childError(err)
			continue
		}
		if w.ctx.Err() != nil {
			return
		}
		if st.Dev != base.Dev {
			r.gap("mount")
			continue
		}
		if slices.Contains(w.exclude, fileID(st)) {
			if !slices.Contains(r.excluded, fileID(st)) {
				r.excluded = append(r.excluded, fileID(st))
			}
			continue
		}
		// Even a protected name, hard link or invalid size can rule
		// out disappearance. Record bytes only after the checks in w.file.
		if w.files != nil && st.Mode&unix.S_IFMT == unix.S_IFREG {
			id := fileID(st)
			if _, seen := w.files[id]; !seen {
				w.sightings.add(w.ctx, id)
				w.files[id] = FileObservation{}
			}
		}
		k := group(kind, name, atRoot)
		if atRoot && strings.EqualFold(name, "Volumes") {
			k = "protected"
		}
		if k == "protected" {
			r.gap("protected")
			continue
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFDIR:
			if depth <= 1 {
				r.gap("depth")
				continue
			}
			if w.ctx.Err() != nil {
				return
			}
			child, e := openChild(fd, name, directoryFlags)
			if e != nil {
				r.childError(e)
				continue
			}
			var actual unix.Stat_t
			sub := os.NewFile(uintptr(child), "child")
			if w.ctx.Err() != nil {
				sub.Close()
				return
			}
			if unix.Fstat(child, &actual) != nil || identity(actual) != identity(st) {
				r.gap("changed")
			} else if w.ctx.Err() == nil {
				w.dir(sub, actual, depth-1, k, false)
			}
			sub.Close()
		case unix.S_IFREG:
			w.file(st, k, observed)
		case unix.S_IFLNK:
			r.gap("link")
		default:
			r.gap("special")
		}
	}
	if w.ctx.Err() != nil {
		return
	}
	var end unix.Stat_t
	if unix.Fstat(fd, &end) != nil || end.Mtim != base.Mtim || end.Ctim != base.Ctim {
		r.gap("changed")
	}
}

func (w *walk) file(st unix.Stat_t, k string, observed time.Time) {
	r := w.report
	id := identity(st)
	if st.Nlink != 1 {
		r.gap("hardlink")
	}
	if w.seen[id] {
		return
	}
	w.seen[id] = true
	if st.Size < 0 || st.Blocks < 0 || st.Size > math.MaxInt64-r.Logical || st.Blocks > (math.MaxInt64-r.Allocated)/512 {
		r.gap("size")
		return
	}
	size := st.Blocks * 512
	if w.files != nil && st.Nlink == 1 {
		w.files[fileID(st)] = FileObservation{Bytes: size, At: observed}
	}
	r.Files++
	r.Logical += st.Size
	r.Allocated += size
	r.Groups[k] += size
	r.Largest = append(r.Largest, Item{ID: id, Group: k, Logical: st.Size, Allocated: size})
	sort.Slice(r.Largest, func(i, j int) bool {
		a, b := r.Largest[i], r.Largest[j]
		if a.Allocated == b.Allocated {
			return a.ID < b.ID
		}
		return a.Allocated > b.Allocated
	})
	if len(r.Largest) > 10 {
		r.Largest = r.Largest[:10]
	}
}

func (r *Inventory) setCapacity(fs unix.Statfs_t) bool {
	info, err := monitor.StatfsCapacity(fs)
	if err != nil || info.Total > math.MaxInt64 {
		return false
	}
	r.CapacityAt = time.Now().UTC()
	r.CapacityKnown = true
	r.Total = int64(info.Total)
	r.Available = int64(info.Avail)
	r.Used = int64(info.Total - info.Free)
	return true
}

// Use a fresh F03 observation for scheduling only. Never inherit a prior
// volume's alert history or infer recovery from this provisional tier.
func (r *Inventory) trigger(l Limits) bool {
	if !r.CapacityKnown || r.Total <= 0 {
		return false
	}
	p := policy.Default()
	f := monitor.Filesystem{Key: "root", Available: monitor.Num(float64(r.Available)), FreeShare: monitor.Num(float64(r.Available) / float64(r.Total))}
	s := monitor.Sample{Time: r.CapacityAt, Filesystems: []monitor.Filesystem{f}}
	v := monitor.Evaluate(p, s, monitor.HistoryView{}, 0)
	r.Tier = Preview(p, v).Filesystems[0].Free.Tier
	if l.Pressure != "" {
		return r.Tier == "critical" || l.Pressure == "warning" && r.Tier == "warning"
	}
	return l.BelowBytes == 0 || r.Available < l.BelowBytes
}

// LossScope projects a fresh sweep into watch history. Keep paths, item
// names and raw inode numbers out of the record.
func (r Inventory) LossScope(t policy.LossTarget) monitor.LossScope {
	x := monitor.LossScope{Kind: t.Kind}
	if !r.Complete || len(r.Gaps) != 0 || r.device == 0 || !r.CapacityKnown {
		x.Gap = "incomplete"
		return x
	}
	x.Device = r.device
	x.Stamp = monitor.GrowthDef(t.Path, fmt.Sprintf("%s/%d", r.Identity, r.mount))
	// Preserve G's stamp unless the walk actually skipped private state.
	for _, id := range r.excluded {
		x.Stamp = monitor.GrowthDef(x.Stamp, fmt.Sprintf("excluded/%d/%d", id.Device, id.Inode))
	}
	n := r.Allocated
	x.Bytes = &n
	return x
}

// TimelineScope can compare the visible portion of a worktree when the
// only exclusions are protected entries such as .git. Keep the exclusion
// explicit. Never feed this subset back into rapid loss estimates.
func (r Inventory) TimelineScope(t policy.LossTarget) (monitor.LossScope, bool) {
	t.Path = ""
	protected := len(r.Gaps) == 1 && r.Gaps["protected"] > 0 && r.CapacityKnown && r.device != 0
	if protected {
		r.Gaps = nil
		r.Complete = true
	}
	x := r.LossScope(t)
	if x.Bytes != nil {
		// Bind mounts share a physical directory. Keep the mount and
		// state exclusion in Stamp for comparisons within each slot.
		x.Root = monitor.GrowthDef("", r.Identity)
	}
	return x, protected
}
