package hygiene

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

type SliceOptions struct {
	Limits
	DirectoryTimeout, Throttle time.Duration
	System                     bool
}

type SliceReport struct {
	Stage      string      `json:"stage"`
	Roots      []SliceRoot `json:"roots"`
	TimedOut   bool        `json:"timed_out"`
	Checkpoint string      `json:"checkpoint"`
	Action     string      `json:"action"`
}

type SliceRoot struct {
	Inventory
	Attempted  int  `json:"attempted"`
	History    Pass `json:"historical_pass"`
	Permission int  `json:"permission"`
	Errors     int  `json:"errors"`
	Timeouts   int  `json:"timeouts"`
	Pending    int  `json:"pending"`
	Skipped    int  `json:"skipped"`
}

func Incremental(ctx context.Context, roots []string, o SliceOptions, token string) (SliceReport, error) {
	return sliceFS().run(ctx, roots, o, token)
}

type sliceOps struct {
	sweepFS
	openDir func(int, string, int) (int, error)
}

func sliceFS() sliceOps {
	return sliceOps{sweepFS{openat: unix.Openat, fstatfs: unix.Fstatfs, statChild: statChild}, openChild}
}

// Stuck system calls retain a slot until close returns. Never queue another
// goroutine behind them, even across repeated calls in the same process.
var directorySlots = make(chan struct{}, 8)

// A saturated walk still needs to validate its root before returning progress.
var validationSlots = make(chan struct{}, 1)
var errBusy = errors.New("directory workers busy")

func (ops sliceOps) bounded(parent context.Context, path string, d *directory, limit int, o SliceOptions) batch {
	ctx, cancel := context.WithTimeout(parent, o.DirectoryTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return batch{err: context.DeadlineExceeded}
	}
	slots := directorySlots
	select {
	case slots <- struct{}{}:
	default:
		if limit != 0 || len(d.branch) != 0 {
			return batch{err: errBusy}
		}
		slots = validationSlots
		select {
		case slots <- struct{}{}:
		default:
			return batch{err: errBusy}
		}
	}
	var attempts atomic.Int32
	done := make(chan batch, 1)
	go func() {
		b := ops.read(ctx, path, d, limit, o.Throttle, &attempts)
		b.attempted = int(attempts.Load())
		<-slots
		done <- b
	}()
	select {
	case b := <-done:
		if ctx.Err() == nil {
			return b
		}
	case <-ctx.Done():
	}
	return batch{err: context.DeadlineExceeded, attempted: int(attempts.Load())}
}

func failure(err error) string {
	switch {
	case errors.Is(err, os.ErrPermission):
		return "permission"
	case err == unix.EXDEV:
		return "mount"
	case err == unix.EOVERFLOW:
		return "limit"
	case err == unix.ESTALE || err == errRoot:
		return "changed"
	case err == context.DeadlineExceeded:
		return "timeout"
	case err == errBusy:
		return "workers_busy"
	default:
		return "error"
	}
}

// Only Inventory describes this invocation. A pass spans multiple calls
// and can never supply the fresh evidence required for review.
type Pass struct {
	totals
	Started   time.Time `json:"started_at,omitzero"`
	Exhausted bool      `json:"exhausted"`
	Compared  bool      `json:"compared"`
	Changed   bool      `json:"changed_since_previous_pass"`
}

type directory struct {
	root   [32]byte
	branch []component
	names  []string
	skips  *atomic.Int64
	pos    position
}

type observation struct {
	name string
	st   unix.Stat_t
	err  error
}

type batch struct {
	attempted  int
	base       unix.Stat_t
	root       [32]byte
	fs         unix.Statfs_t
	capacityAt time.Time
	kind       string
	resolved   []string
	pos        position
	entries    []observation
	err        error
}

func nameHash(name string) [16]byte {
	h := sha256.Sum256([]byte(name))
	return [16]byte(h[:16])
}

func rootStamp(st unix.Stat_t, mount uint64) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s %d", identity(st), mount)))
}

func fileStamp(st unix.Stat_t) [32]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("%s %v %v", identity(st), st.Ctim, st.Mtim)))
}

func childGroup(kind, name string, atRoot bool) string {
	if atRoot && strings.EqualFold(name, "Volumes") {
		return "protected"
	}
	return group(kind, name, atRoot)
}

// A cached name lives only for this slice. On restart enumerate the
// pinned parent, then check the opened child's inode and mount.
func resolve(ctx context.Context, f *os.File, want component, skips *atomic.Int64) (string, error) {
	for range maxNames {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if skips.Add(-1) < 0 {
			return "", errNames
		}
		names, err := f.Readdirnames(1)
		if err == io.EOF {
			return "", unix.ESTALE
		}
		if err != nil {
			return "", err
		}
		if len(names) != 1 {
			return "", unix.EIO
		}
		if nameHash(names[0]) == want.Hash {
			return names[0], nil
		}
	}
	return "", unix.EOVERFLOW
}

func (ops sliceOps) read(ctx context.Context, path string, d *directory, limit int, delay time.Duration, attempts *atomic.Int32) (b batch) {
	fd, err := ops.openRoot(ctx, path)
	if err != nil {
		b.err = err
		return
	}
	f := os.NewFile(uintptr(fd), "directory")
	defer func() { f.Close() }()
	b.kind = rootGroup(path)
	var mount uint64
	for level := 0; ; level++ {
		if ctx.Err() != nil {
			return
		}
		if b.err = unix.Fstat(fd, &b.base); b.err != nil || ctx.Err() != nil {
			return
		}
		m, e := mountID(fd, b.base)
		if e != nil || ctx.Err() != nil {
			b.err = e
			return
		}
		if level == 0 {
			mount = m
			b.root = rootStamp(b.base, m)
			if d.root != ([32]byte{}) && d.root != b.root {
				b.err = errRoot
				return
			}
			if limit > 0 {
				if b.err = ops.statChild(ctx, fd, ".", &unix.Stat_t{}); b.err != nil || ctx.Err() != nil {
					return
				}
				if b.err = ops.fstatfs(fd, &b.fs); b.err != nil || ctx.Err() != nil {
					return
				}
				b.capacityAt = time.Now().UTC()
			}
		} else if m != mount {
			b.err = unix.EXDEV
			return
		} else if b.base.Ino != d.branch[level-1].Ino {
			b.err = unix.ESTALE
			return
		}
		if level == len(d.branch) {
			if limit == 0 {
				return
			}
			break
		}
		name := d.names[level]
		if name == "" {
			name, b.err = resolve(ctx, f, d.branch[level], d.skips)
			if b.err != nil || ctx.Err() != nil {
				return
			}
		}
		b.resolved = append(b.resolved, name)
		b.kind = childGroup(b.kind, name, level == 0 && path == "/")
		if b.kind == "protected" {
			b.err = unix.ESTALE
			return
		}
		next, e := ops.openDir(fd, name, directoryFlags)
		if e != nil {
			b.err = e
			return
		}
		f.Close()
		fd = next
		f = os.NewFile(uintptr(fd), "directory")
	}
	b.pos = d.pos
	stamp := fileStamp(b.base)
	if b.pos.Offset > 0 && b.pos.Stamp != stamp {
		b.err = unix.ESTALE
		return
	}
	b.pos.Stamp = stamp
	// Portable directory offsets are unavailable across process exits.
	// Skip names only in this directory and verify their order.
	h := sha256.New()
	for i := uint32(0); i < b.pos.Offset; i++ {
		if ctx.Err() != nil {
			return
		}
		if d.skips.Add(-1) < 0 {
			b.err = errNames
			return
		}
		names, e := f.Readdirnames(1)
		if e != nil && e != io.EOF {
			b.err = e
			return
		}
		if e != nil || len(names) != 1 {
			b.err = unix.ESTALE
			return
		}
		io.WriteString(h, names[0]+"\x00")
	}
	if b.pos.Offset > 0 && b.pos.Names != [32]byte(h.Sum(nil)) {
		b.err = unix.ESTALE
		return
	}
	// Return a short page while there is still time to verify and close it.
	deadline, _ := ctx.Deadline()
	soft := deadline.Add(-time.Until(deadline) / 4)
	dirs := 0
	for len(b.entries) < limit && dirs < pageDirs && ctx.Err() == nil {
		if len(b.entries) > 0 && time.Now().After(soft) {
			break
		}
		if b.pos.Offset == maxNames {
			break
		}
		attempts.Add(1)
		if ctx.Err() != nil {
			return
		}
		names, e := f.Readdirnames(1)
		if ctx.Err() != nil {
			return
		}
		if e == io.EOF {
			attempts.Add(-1)
			b.pos.EOF = true
			break
		}
		if e != nil {
			b.err = e
			return
		}
		if len(names) != 1 {
			b.err = unix.EIO
			return
		}
		if delay > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return
		}
		x := observation{name: names[0]}
		x.err = ops.statChild(ctx, fd, x.name, &x.st)
		if x.st.Mode&unix.S_IFMT == unix.S_IFDIR {
			dirs++
		}
		b.entries = append(b.entries, x)
		io.WriteString(h, x.name+"\x00")
		b.pos.Offset++
	}
	b.pos.Names = [32]byte(h.Sum(nil))
	if ctx.Err() != nil {
		return
	}
	var end unix.Stat_t
	if e := unix.Fstat(fd, &end); e != nil {
		b.err = e
	} else if stamp != fileStamp(end) {
		b.err = unix.ESTALE
	}
	return
}

var errNames = errors.New("name budget exhausted")
var errRoot = errors.New("root changed")

func (ops sliceOps) run(parent context.Context, roots []string, o SliceOptions, token string) (SliceReport, error) {
	n := len(roots)
	if n < 1 || n > 16 || !o.Valid() || o.Pressure != "" || o.BelowBytes != 0 ||
		o.DirectoryTimeout <= 0 || o.DirectoryTimeout > MaxSweepBudget ||
		o.Throttle < 0 || o.Throttle > time.Second || len(token) > MaxCheckpoint {
		return SliceReport{}, errInvalidSlice
	}
	for _, path := range roots {
		if len(path) > 4096 || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			return SliceReport{}, errInvalidSlice
		}
	}
	scope := sha256.Sum256([]byte(fmt.Sprintf("F2 %t %d %q", o.System, o.Depth, roots)))
	p := checkpoint{Scope: scope, Roots: make([]cursor, n)}
	if token != "" && !p.decode(token, o.Depth) {
		return SliceReport{}, errInvalidSlice
	}
	ctx, cancel := context.WithTimeout(parent, o.Budget)
	defer cancel()
	s := SliceReport{Stage: "incremental", Roots: make([]SliceRoot, n), Action: "Keep your checkpoint private. Historical totals can be stale. No cleanup authorized."}
	left := o.Entries
	deadline, _ := ctx.Deadline()
	for turn := range n {
		i := (int(p.Next) + turn) % n
		c, r := &p.Roots[i], &s.Roots[i]
		share := (left + n - turn - 1) / (n - turn)
		remaining := time.Until(deadline)
		if ctx.Err() != nil {
			r.gap("timeout")
		} else if share > 0 && (turn == 0 || remaining > o.Throttle) {
			// Only roots with an entry allowance share the clock. Give each
			// turn room for one delay and a lookup within the slice deadline.
			funded := min(left, n-turn)
			turnTime := max(remaining/time.Duration(funded), 2*o.Throttle)
			rootCtx, stop := context.WithTimeout(ctx, turnTime)
			ops.scan(rootCtx, roots[i], o, share, maxRanges/n, c, r)
			stop()
			left -= r.Attempted
		}
		r.finish(c)
	}
	p.Next = uint8((int(p.Next) + 1) % n)
	s.TimedOut = ctx.Err() != nil
	s.Checkpoint = p.encode()
	return s, nil
}

func (r *SliceRoot) finish(c *cursor) {
	for _, f := range c.stack {
		r.Pending += len(f.queue)
		if !f.EOF {
			r.Pending++
		}
	}
	if c.Started == 0 {
		r.Pending = 1
	}
	if r.Pending > 0 {
		r.gap("pending")
	}
	for reason, count := range r.Gaps {
		switch reason {
		case "permission":
			r.Permission += count
		case "timeout":
			r.Timeouts += count
		case "error", "changed", "size", "capacity", "workers_busy", "limit":
			r.Errors += count
		case "pending":
			continue
		}
		r.Skipped += count
	}
	if c.Started != 0 {
		r.History = Pass{totals: c.Totals, Started: time.Unix(0, c.Started).UTC(), Exhausted: r.Pending == 0}
		r.History.Compared = r.History.Exhausted && c.Previous != ([32]byte{})
		r.History.Changed = r.History.Compared && c.Previous != c.Digest
	}
	r.At = time.Now().UTC()
	r.Attribute(nil)
	r.Advice = recommend(r.Inventory)
}

// Descend through queued siblings before continuing a wide parent.
// Only the active branch and unvisited siblings survive a restart.
func (c *cursor) advance(checkParent func()) {
	leaf := len(c.stack)
	for len(c.stack) > 0 {
		f := &c.stack[len(c.stack)-1]
		if len(f.queue) > 0 {
			child := f.queue[0]
			f.queue = f.queue[1:]
			c.stack = append(c.stack, frame{position: position{Component: child}})
			return
		}
		if !f.EOF {
			return
		}
		if len(c.stack) < leaf && f.Stamp != ([32]byte{}) {
			checkParent()
		}
		c.stack = c.stack[:len(c.stack)-1]
	}
}

func (ops sliceOps) scan(ctx context.Context, path string, o SliceOptions, share, capacity int, c *cursor, r *SliceRoot) {
	if rootGroup(path) == "protected" {
		r.gap("protected")
		return
	}
	// Page commits advance the stack in place. Keep a copy for retry if
	// the final root check fails. Queues only drop elements at the front.
	prior := *c
	prior.stack = append([]frame(nil), c.stack...)
	if len(c.stack) == 0 {
		*c = cursor{progress: progress{Root: c.Root, Previous: c.Previous}, stack: []frame{{}}}
		if prior.Started != 0 {
			c.Previous = prior.Digest
		}
		r.Complete = true
	}
	r.Groups = make(map[string]int64)
	newIDs := make(map[uint64]bool)
	names := make(map[component]string)
	var skips atomic.Int64
	skips.Store(2 * maxNames)
	deadline, _ := ctx.Deadline()
	stopAt := deadline.Add(-min(time.Until(deadline)/8, 50*time.Millisecond))
	account := pageAccount{
		cursor: c, root: r, names: names, newIDs: newIDs, depth: o.Depth, capacity: capacity,
		walk: walk{seen: make(map[string]bool), report: &r.Inventory},
	}
	currentDirectory := func() *directory {
		d := &directory{root: c.Root, pos: c.stack[len(c.stack)-1].position, skips: &skips}
		for _, f := range c.stack[1:] {
			d.branch = append(d.branch, f.Component)
			d.names = append(d.names, names[f.Component])
		}
		return d
	}
	// EOF can precede an entire subtree. Check the parent again after
	// its last child. The final root check covers the outermost frame.
	var rootStampAtEOF [32]byte
	rootChanged := false
	checkParent := func() {
		if rootChanged {
			return
		}
		d := currentDirectory()
		if len(d.branch) == 0 {
			rootStampAtEOF = d.pos.Stamp
			return
		}
		// Leave time for the final root check even on a short turn.
		opts := o
		opts.DirectoryTimeout = min(o.DirectoryTimeout, time.Until(stopAt))
		check := ops.bounded(ctx, path, d, 0, opts)
		if check.err == errRoot {
			rootChanged = true
		} else if check.err == errNames {
			r.gap("limit")
		} else if check.err != nil {
			r.gap(failure(check.err))
		} else if fileStamp(check.base) != d.pos.Stamp {
			r.gap("changed")
		}
	}
	for pages := 0; !rootChanged && len(c.stack) > 0 && r.Attempted < share && pages < min(512, share+1); pages++ {
		if ctx.Err() != nil {
			r.gap("timeout")
			break
		}
		if pages > 0 && (time.Now().After(stopAt) || o.Throttle > 0 && time.Until(stopAt) < 2*o.Throttle) {
			break
		}
		top := &c.stack[len(c.stack)-1]
		d := currentDirectory()
		opts := o
		// Reserve one delay before splitting time with the final root check.
		opts.DirectoryTimeout = min(o.DirectoryTimeout, (time.Until(deadline)+o.Throttle)/2)
		limit := share - r.Attempted
		if o.Throttle > 0 {
			limit = min(limit, max(1, int(opts.DirectoryTimeout/o.Throttle/2)))
		}
		b := ops.bounded(ctx, path, d, limit, opts)
		r.Attempted += b.attempted
		if b.err == errNames {
			if pages > 0 {
				break
			}
			// The branch alone exhausted the allowance. Retrying the
			// same first page would stall every subsequent invocation.
			b.err = unix.EOVERFLOW
		}
		if b.err == errRoot {
			rootChanged = true
			break
		}
		unstable := b.err == unix.ESTALE && len(b.entries) > 0
		if unstable {
			// Keep lookup failures and child hints. Recheck each child
			// before descent and discard file sizes from this page.
			r.gap("changed")
			b.pos.EOF = true
			b.pos.Stamp = [32]byte{}
		} else if b.err != nil {
			r.gap(failure(b.err))
			if b.err == errBusy || ctx.Err() != nil || c.Started == 0 {
				break
			}
			top.EOF = true
			c.advance(checkParent)
			continue
		}
		if c.Started == 0 {
			c.Started = b.capacityAt.UnixNano()
			c.Root = b.root
			c.Digest = b.root
		}
		if !r.CapacityKnown {
			if !r.setCapacity(b.fs) {
				r.gap("capacity")
				break
			}
			r.CapacityAt = b.capacityAt
			r.trigger(o.Limits)
			r.Identity = fmt.Sprintf("%x", c.Root[:16])
		}
		for i, name := range b.resolved {
			names[d.branch[i]] = name
		}
		top.position = b.pos
		if top.Offset == maxNames {
			top.EOF = true
			r.gap("limit")
		}
		account.addPage(b, unstable, path == "/" && len(d.branch) == 0)
		c.advance(checkParent)
	}
	if rootChanged {
		*c = cursor{}
		r.Inventory = Inventory{Gaps: r.Gaps}
		r.gap("changed")
		return
	}
	if c.Started == 0 {
		c.stack = nil
		return
	}
	if r.CapacityKnown || rootStampAtEOF != ([32]byte{}) {
		check := ops.bounded(ctx, path, &directory{root: c.Root}, 0, o)
		if check.err != nil {
			*c = prior
			if check.err == errRoot {
				*c = cursor{}
			}
			r.Inventory = Inventory{Gaps: r.Gaps}
			r.gap(failure(check.err))
			return
		}
		if rootStampAtEOF != ([32]byte{}) && fileStamp(check.base) != rootStampAtEOF {
			r.gap("changed")
		}
	}
	c.merge(newIDs)
	c.Totals.Entries += int64(r.Entries)
	c.Totals.Files += int64(r.Files)
	c.Totals.Logical += r.Logical
	c.Totals.Allocated += r.Allocated
	// Only committed slices contribute gaps. finish adds pending work later.
	for _, count := range r.Gaps {
		c.Totals.Skipped += int64(count)
	}
}

type pageAccount struct {
	*cursor
	root            *SliceRoot
	names           map[component]string
	newIDs          map[uint64]bool
	depth, capacity int
	walk
}

func (a *pageAccount) addPage(b batch, unstable, atRoot bool) {
	r := a.root
	top := &a.stack[len(a.stack)-1]
	for _, x := range b.entries {
		st := x.st
		if unstable && x.err == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR {
			continue
		}
		r.Entries++
		a.Digest = sha256.Sum256([]byte(fmt.Sprintf("%x %q %s %d %d %d %d %v %v %v", a.Digest, x.name, identity(st), st.Mode, st.Nlink, st.Size, st.Blocks, st.Ctim, st.Mtim, x.err)))
		k := childGroup(b.kind, x.name, atRoot)
		switch {
		case x.err != nil:
			r.gap(failure(x.err))
		case st.Dev != b.base.Dev:
			r.gap("mount")
		case k == "protected":
			r.gap("protected")
		case st.Mode&unix.S_IFMT == unix.S_IFLNK:
			r.gap("link")
		case st.Mode&unix.S_IFMT == unix.S_IFDIR:
			if len(a.stack) >= a.depth {
				r.gap("depth")
				continue
			}
			child := component{nameHash(x.name), st.Ino}
			top.queue = append(top.queue, child)
			a.names[child] = x.name
		case st.Mode&unix.S_IFMT != unix.S_IFREG:
			r.gap("special")
		case st.Nlink != 1:
			r.gap("hardlink")
		case a.newIDs[st.Ino] || a.contains(st.Ino):
			r.gap("alias")
		case len(a.ranges)+len(a.newIDs) >= a.capacity:
			r.gap("limit")
		case st.Size < 0 || st.Blocks < 0 ||
			st.Size > math.MaxInt64-a.Totals.Logical-r.Logical ||
			st.Blocks > (math.MaxInt64-a.Totals.Allocated-r.Allocated)/512:
			r.gap("size")
		default:
			a.newIDs[st.Ino] = true
			a.file(st, k, time.Time{})
		}
	}
}
