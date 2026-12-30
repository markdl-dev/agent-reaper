package hygiene

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"
)

func fixtureSlice(n int) SliceOptions {
	return SliceOptions{Limits: Limits{Depth: 16, Entries: n, Budget: 10 * time.Second}, DirectoryTimeout: 5 * time.Second}
}

func TestIncrementalFlat(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const total = 100003
	for i := range total {
		if err := os.WriteFile(fmt.Sprintf("%s/%d", d, i), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	token := ""
	ops := sliceFS()
	var calls atomic.Int32
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		if name != "." {
			calls.Add(1)
		}
		return statChild(ctx, fd, name, st)
	}
	for i := range 11 {
		calls.Store(0)
		s, err := ops.run(t.Context(), []string{d}, fixtureSlice(10000), token)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Roots[0]
		if r.History.Files != int64(min(total, (i+1)*10000)) || r.History.Logical != r.History.Files || r.Complete || r.History.Exhausted != (i == 10) || int(calls.Load()) != r.Files || r.Files > 10000 || r.History.Skipped != 0 {
			t.Fatalf("%+v", r)
		}
		token = s.Checkpoint
	}
}

func TestIncrementalRestart(t *testing.T) {
	d := tree(t)
	roots := []string{d}
	o := fixtureSlice(4)
	a, _ := Incremental(t.Context(), roots, o, "")
	if !a.Roots[0].Complete || a.Roots[0].Files != 2 {
		t.Fatal(a)
	}
	if err := os.WriteFile(d+"/.claude/private-name", []byte("longer"), 0600); err != nil {
		t.Fatal(err)
	}
	b, _ := Incremental(t.Context(), roots, o, a.Checkpoint)
	if !b.Roots[0].History.Changed || b.Roots[0].Files != 2 || b.Roots[0].Logical != 14 || !b.Roots[0].Complete {
		t.Fatal(b)
	}
	if err := os.Link(d+"/private-name", d+"/duplicate"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(d, d+"/link"); err != nil {
		t.Fatal(err)
	}
	c, _ := Incremental(t.Context(), roots, o, b.Checkpoint)
	final, _ := Incremental(t.Context(), roots, o, c.Checkpoint)
	r := final.Roots[0]
	if r.History.Files != 1 || r.History.Logical != 6 || r.Complete || r.History.Skipped != 3 || !r.History.Exhausted {
		t.Fatal(r)
	}
}

func TestIncrementalTurns(t *testing.T) {
	roots := []string{tree(t), tree(t)}
	o := fixtureSlice(1)
	o.System = true
	a, _ := Incremental(t.Context(), roots, o, "")
	b, _ := Incremental(t.Context(), roots, o, a.Checkpoint)
	if a.Roots[0].Entries != 1 || a.Roots[1].Pending != 1 || b.Roots[1].Entries != 1 {
		t.Fatal(a, b)
	}
	o.Budget = time.Nanosecond
	c, _ := Incremental(t.Context(), roots, o, b.Checkpoint)
	if !c.TimedOut || c.Roots[0].Complete || c.Roots[1].Complete {
		t.Fatal(c)
	}
}

func TestIncrementalGaps(t *testing.T) {
	d := tree(t)
	for _, n := range []string{"denied", "slow", "mount", "bad"} {
		if err := os.Mkdir(d+"/"+n, 0700); err != nil {
			t.Fatal(err)
		}
	}
	release := make(chan struct{})
	defer close(release)
	ops := sliceFS()
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		switch name {
		case "mount":
			return unix.EXDEV
		case "bad":
			return unix.EIO
		}
		return statChild(ctx, fd, name, st)
	}
	open := ops.openDir
	ops.openDir = func(fd int, name string, flags int) (int, error) {
		switch name {
		case "slow":
			<-release
		case "denied":
			return -1, unix.EACCES
		}
		return open(fd, name, flags)
	}
	o := fixtureSlice(50)
	o.DirectoryTimeout = 100 * time.Millisecond
	s, _ := ops.run(t.Context(), []string{d, tree(t)}, o, "")
	r := s.Roots[0]
	if r.Complete || r.Timeouts != 1 || r.Permission != 1 || r.Errors != 1 || r.Gaps["mount"] != 1 || r.Files != 2 || !s.Roots[1].Complete {
		t.Fatal(s)
	}
}

func TestIncrementalTinySharesFinish(t *testing.T) {
	roots := []string{tree(t), tree(t), tree(t)}
	o := fixtureSlice(1)
	token := ""
	finished := make(map[int]bool)
	for range 24 {
		s, err := Incremental(t.Context(), roots, o, token)
		if err != nil {
			t.Fatal(err)
		}
		token = s.Checkpoint
		fresh := 0
		for i, r := range s.Roots {
			fresh += r.Attempted
			if r.History.Exhausted {
				finished[i] = true
				if r.History.Files != 2 || r.History.Logical != 12 || r.History.Skipped != 0 {
					t.Fatal(r)
				}
			}
		}
		if fresh > 1 {
			t.Fatal("exceeded entry share")
		}
		if len(finished) == len(roots) {
			return
		}
	}
	t.Fatal("rotation failed to reach EOF")
}

func TestIncrementalReplace(t *testing.T) {
	d := tree(t)
	o := fixtureSlice(2)
	roots := []string{d}
	a, _ := Incremental(t.Context(), roots, o, "")
	if err := os.Rename(d, d+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	ops := sliceFS()
	ops.statChild = func(context.Context, int, string, *unix.Stat_t) error { panic("probed replacement") }
	b, err := ops.run(t.Context(), roots, o, a.Checkpoint)
	if err != nil || b.Roots[0].Gaps["changed"] != 1 || b.Roots[0].Files != 0 {
		t.Fatal(b, err)
	}
}

func TestIncrementalMountRestart(t *testing.T) {
	roots := []string{tree(t)}
	o := fixtureSlice(2)
	a, _ := Incremental(t.Context(), roots, o, "")
	ops := sliceFS()
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		if name == "private-name" || name == ".claude" {
			return unix.EXDEV
		}
		return statChild(ctx, fd, name, st)
	}
	b, err := ops.run(t.Context(), roots, o, a.Checkpoint)
	if err != nil || b.Roots[0].Complete || b.Roots[0].Files != 0 || b.Roots[0].Gaps["mount"] == 0 {
		t.Fatal(b, err)
	}
}

func TestIncrementalWorkerLimit(t *testing.T) {
	d := tree(t)
	o := fixtureSlice(10)
	o.DirectoryTimeout = 20 * time.Millisecond
	release := make(chan struct{})
	ops := sliceFS()
	ops.openat = func(int, string, int, uint32) (int, error) { <-release; return -1, unix.EIO }
	defer func() {
		close(release)
		deadline := time.Now().Add(time.Second)
		for len(directorySlots) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if len(directorySlots) != 0 {
			t.Error("workers did not release slots")
		}
	}()
	for range cap(directorySlots) + 1 {
		s, _ := ops.run(t.Context(), []string{d}, o, "")
		if s.Roots[0].Complete {
			t.Fatal(s)
		}
	}
	s, _ := ops.run(t.Context(), []string{d}, o, "")
	if s.Roots[0].Gaps["workers_busy"] != 1 || s.Roots[0].Pending == 0 {
		t.Fatal(s)
	}
}

func TestIncrementalPacing(t *testing.T) {
	o := fixtureSlice(5)
	o.Throttle = 5 * time.Millisecond
	d := tree(t)
	start := time.Now()
	s, err := Incremental(t.Context(), []string{d}, o, "")
	if err != nil || !s.Roots[0].Complete || time.Since(start) < 3*o.Throttle {
		t.Fatal(s, err)
	}
}

func TestIncrementalThrottleBudget(t *testing.T) {
	roots := []string{tree(t), tree(t)}
	o := fixtureSlice(2)
	o.System = true
	o.Throttle = time.Second
	for _, budget := range []time.Duration{3 * time.Second, 1500 * time.Millisecond} {
		t.Run(budget.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				o.Budget = budget
				token := ""
				for turn := range roots {
					start := time.Now()
					s, err := Incremental(t.Context(), roots, o, token)
					if err != nil || s.TimedOut || time.Since(start) >= budget {
						t.Fatalf("turn %d exceeded budget or failed, err %v", turn, err)
					}
					token = s.Checkpoint
					for i, r := range s.Roots {
						want := 1
						if i != turn && budget < 2*o.Throttle {
							want = 0
						}
						if r.Entries != want || r.Attempted != want || r.Skipped != 0 || r.Pending == 0 {
							t.Fatalf("turn %d root %d got %+v", turn, i, r)
						}
					}
				}
			})
		})
	}
}

func TestIncrementalThrottlePageDeadline(t *testing.T) {
	roots := []string{tree(t), tree(t), tree(t), tree(t), tree(t), tree(t)}
	ops := sliceFS()
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		if name != "." {
			time.Sleep(750 * time.Millisecond)
		}
		return statChild(ctx, fd, name, st)
	}
	synctest.Test(t, func(t *testing.T) {
		o := fixtureSlice(1)
		o.Throttle = time.Second
		o.DirectoryTimeout = 2 * time.Second
		s, err := ops.run(t.Context(), roots, o, "")
		if err != nil || s.Roots[0].Entries != 1 {
			t.Fatal("unfunded roots took time from the first lookup", err)
		}
		o.DirectoryTimeout = 500 * time.Millisecond
		start := time.Now()
		s, err = ops.run(t.Context(), roots, o, s.Checkpoint)
		if err != nil || s.Roots[1].Timeouts != 1 || s.Roots[1].Entries != 0 || time.Since(start) != o.DirectoryTimeout {
			t.Fatal("throttle overrode the directory deadline", err)
		}
	})
}

func TestIncrementalScope(t *testing.T) {
	var roots []string
	for range 16 {
		roots = append(roots, tree(t))
	}
	o := fixtureSlice(100)
	s, err := Incremental(t.Context(), roots, o, "")
	if err != nil || len(s.Checkpoint) >= MaxCheckpoint {
		t.Fatal(err)
	}
	if _, err := Incremental(t.Context(), roots, o, s.Checkpoint); err != nil {
		t.Fatal(err)
	}
	roots[0], roots[1] = roots[1], roots[0]
	if _, err := Incremental(t.Context(), roots, o, s.Checkpoint); err == nil {
		t.Fatal("accepted reordered roots")
	}
}

func TestIncrementalStallChargesEntry(t *testing.T) {
	d := tree(t)
	if err := os.Mkdir(d+"/sibling", 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(d+"/sibling/"+name, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Stall the first nested lookup regardless of the filesystem's enumeration order.
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	ops := sliceFS()
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		if name != "." && calls.Add(1) == 4 {
			<-release
		}
		return statChild(ctx, fd, name, st)
	}
	o := fixtureSlice(5)
	o.DirectoryTimeout = 100 * time.Millisecond
	s, err := ops.run(t.Context(), []string{d}, o, "")
	r := s.Roots[0]
	if err != nil || r.Timeouts != 1 || r.Complete || r.Attempted != 5 || r.Files != 2 || r.Pending == 0 || calls.Load() != 5 {
		t.Fatal(r, err)
	}
}

func TestIncrementalQueuedProtection(t *testing.T) {
	for _, mode := range []string{"link", "mount", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			root := tree(t)
			opts := fixtureSlice(2)
			a, err := Incremental(t.Context(), []string{root}, opts, "")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := base64.RawURLEncoding.DecodeString(a.Checkpoint)
			if err != nil || bytes.Contains(raw, []byte(root)) || bytes.Contains(raw, []byte(".claude")) || bytes.Contains(raw, []byte("private-name")) {
				t.Fatal("checkpoint exposes path")
			}
			child := root + "/.claude"
			ops := sliceFS()
			switch mode {
			case "mount":
				ops.openDir = func(int, string, int) (int, error) { return -1, unix.EXDEV }
			case "link", "replacement":
				if err := os.Rename(child, child+"-old"); err != nil {
					t.Fatal(err)
				}
				if mode == "link" {
					if err := os.Symlink(child+"-old", child); err != nil {
						t.Fatal(err)
					}
				} else if err := os.Mkdir(child, 0700); err != nil {
					t.Fatal(err)
				}
			}
			ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
				if name != "." {
					panic("probed substituted subtree")
				}
				return statChild(ctx, fd, name, st)
			}
			b, err := ops.run(t.Context(), []string{root}, opts, a.Checkpoint)
			if err != nil || b.Roots[0].Complete || b.Roots[0].Skipped == 0 || b.Roots[0].Files != 0 || mode == "mount" && b.Roots[0].Gaps["mount"] != 1 {
				t.Fatal(err, b.Roots)
			}
		})
	}
}

func TestIncrementalHistoricalEdit(t *testing.T) {
	d := tree(t)
	o := fixtureSlice(3)
	first, err := Incremental(t.Context(), []string{d}, o, "")
	if err != nil || first.Roots[0].History.Logical != 12 {
		t.Fatal(err, first.Roots)
	}
	if err := os.WriteFile(d+"/.claude/private-name", []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	second, err := Incremental(t.Context(), []string{d}, o, first.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	r := second.Roots[0]
	if r.Complete || !r.History.Exhausted || r.Files != 0 || r.Logical != 0 || len(r.Largest) > 0 {
		t.Fatal(r)
	}
	o.Entries = 4
	final, err := Incremental(t.Context(), []string{d}, o, second.Checkpoint)
	if err != nil || !final.Roots[0].History.Changed || final.Roots[0].History.Logical != 19 || final.Roots[0].Files != 2 {
		t.Fatal(err, final.Roots)
	}
}

func TestIncrementalMove(t *testing.T) {
	d := tree(t)
	o := fixtureSlice(2)
	a, err := Incremental(t.Context(), []string{d}, o, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(d+"/private-name", d+"/.claude/moved"); err != nil {
		t.Fatal(err)
	}
	b, err := Incremental(t.Context(), []string{d}, fixtureSlice(10), a.Checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	r := b.Roots[0]
	if r.Complete || r.Gaps["alias"] != 1 || r.Gaps["changed"] != 1 || r.History.Files != 2 || r.History.Logical != 12 || r.Logical != 4 {
		t.Fatal(r)
	}
}

func TestIncrementalChurn(t *testing.T) {
	roots := []string{tree(t), tree(t)}
	o := fixtureSlice(4)
	o.System = true
	ops := sliceFS()
	var once atomic.Bool
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		if name != "." && once.CompareAndSwap(false, true) {
			if err := os.WriteFile(roots[0]+"/new", []byte("ignored"), 0600); err != nil {
				return err
			}
		}
		return statChild(ctx, fd, name, st)
	}
	first, err := ops.run(t.Context(), roots, o, "")
	if err != nil || first.Roots[0].Gaps["changed"] != 1 || first.Roots[0].Files != 0 {
		t.Fatal(err, first.Roots)
	}
	second, err := ops.run(t.Context(), roots, o, first.Checkpoint)
	if err != nil || second.Roots[0].Logical != 4 || second.Roots[0].Complete || second.Roots[1].History.Logical != 12 {
		t.Fatal(err, second.Roots)
	}
}

func TestIncrementalHardLinks(t *testing.T) {
	d := tree(t) + "/.claude"
	if err := os.Link(d+"/private-name", d+"/duplicate"); err != nil {
		t.Fatal(err)
	}
	roots := []string{d}
	o := fixtureSlice(3)
	ordinary := Sweep(t.Context(), roots, o.Limits).Roots[0]
	if ordinary.Files != 1 || ordinary.Logical != 4 {
		t.Fatal(ordinary)
	}
	s, err := Incremental(t.Context(), roots, o, "")
	if err != nil {
		t.Fatal(err)
	}
	r := s.Roots[0]
	if r.Files != 0 || r.Logical != 0 || r.Gaps["hardlink"] != 2 || r.Complete {
		t.Fatal(r)
	}
	if digest, err := hex.DecodeString(r.Identity); err != nil || len(digest) != 16 || r.Identity == ordinary.Identity {
		t.Fatalf("unexpected root IDs %q and %q", ordinary.Identity, r.Identity)
	}
}

func TestIncrementalInvalidFileMetadata(t *testing.T) {
	for _, field := range []string{"size", "blocks"} {
		t.Run(field, func(t *testing.T) {
			roots := []string{tree(t) + "/.claude"}
			o := fixtureSlice(1)
			ops := sliceFS()
			ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
				err := statChild(ctx, fd, name, st)
				if err == nil && name == "private-name" {
					if field == "size" {
						st.Size = -1
					} else {
						st.Blocks = -1
					}
				}
				return err
			}
			first, err := ops.run(t.Context(), roots, o, "")
			if err != nil {
				t.Fatal(err)
			}
			r := first.Roots[0]
			if r.Gaps["size"] != 1 || r.Errors != 1 || r.Files != 0 || r.Pending != 1 || first.Checkpoint == "" {
				t.Fatal(r)
			}
			next, err := Incremental(t.Context(), roots, o, first.Checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			r = next.Roots[0]
			h := r.History
			if r.Complete || !h.Exhausted || h.Entries != 1 || h.Skipped != 1 || h.Files != 0 || h.Logical != 0 || h.Allocated != 0 {
				t.Fatal(r)
			}
		})
	}
}

func TestIncrementalHostileRecords(t *testing.T) {
	var root [32]byte
	root[0] = 1
	files := func(n int64, spans ...inodeRange) cursor {
		return cursor{progress: progress{Started: 1, Root: root, Totals: totals{Entries: n, Files: n}}, ranges: spans}
	}
	for i, c := range []cursor{
		{progress: progress{Started: 1, Root: root, Totals: totals{Logical: -1}}},
		{progress: progress{Started: 1, Root: root}, stack: make([]frame, 3)},
		{progress: progress{Started: 1, Root: root}, stack: []frame{{position: position{Offset: maxNames + 1}}}},
		{progress: progress{Started: 1, Root: root}, stack: []frame{{queue: make([]component, pageDirs+1)}}},
		files(10, inodeRange{1, 5}, inodeRange{4, 8}),
		files(1, inodeRange{0, math.MaxUint64}),
		files(1),
		files(3, inodeRange{1, 2}, inodeRange{5, 6}),
		files(4, inodeRange{1, 2}, inodeRange{5, 5}),
	} {
		p := checkpoint{Roots: []cursor{c}}
		out := checkpoint{Roots: make([]cursor, 1)}
		if out.decode(p.encode(), 2) {
			t.Errorf("accepted malformed record %d with valid checksum", i)
		}
	}
	p := checkpoint{Roots: []cursor{files(3, inodeRange{0, 0}, inodeRange{math.MaxUint64 - 1, math.MaxUint64})}}
	out := checkpoint{Roots: make([]cursor, 1)}
	if !out.decode(p.encode(), 2) {
		t.Fatal("rejected valid inode ranges")
	}
}

func TestIncrementalDirectoryPages(t *testing.T) {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const dirs = 2*pageDirs + 3
	for i := range dirs {
		path := fmt.Sprintf("%s/%d/sub", d, i)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path+"/one", []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	token := ""
	for turn := range 60 {
		budget := 5
		if turn == 0 {
			budget = 2 * pageDirs
		}
		ops := sliceFS()
		var lookups atomic.Int32
		ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
			if name != "." {
				lookups.Add(1)
			}
			return statChild(ctx, fd, name, st)
		}
		s, err := ops.run(t.Context(), []string{d}, fixtureSlice(budget), token)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Roots[0]
		if int(lookups.Load()) > budget || r.Skipped != 0 || r.Attempted != int(lookups.Load()) {
			t.Fatal(r)
		}
		if r.History.Exhausted {
			if r.History.Files != dirs || r.History.Logical != 2*dirs || r.History.Entries != 3*dirs {
				t.Fatal(r)
			}
			return
		}
		token = s.Checkpoint
	}
	t.Fatal("failed to exhaust directory pages")
}

func stallSecondRootOpen(t *testing.T, d string) sliceOps {
	t.Helper()
	ops := sliceFS()
	var visits atomic.Int32
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	ops.openat = func(fd int, name string, flags int, mode uint32) (int, error) {
		if name == filepath.Base(d) && visits.Add(1) == 2 {
			<-release
		}
		return unix.Openat(fd, name, flags, mode)
	}
	return ops
}

func TestIncrementalFinalTimeout(t *testing.T) {
	d := tree(t)
	o := fixtureSlice(2)
	a, err := Incremental(t.Context(), []string{d}, o, "")
	if err != nil {
		t.Fatal(err)
	}
	o.Entries = 1
	o.DirectoryTimeout = 100 * time.Millisecond
	b, err := stallSecondRootOpen(t, d).run(t.Context(), []string{d}, o, a.Checkpoint)
	if err != nil || b.Roots[0].Timeouts != 1 || b.Roots[0].Files != 0 || b.Roots[0].History.Files != 1 || b.Checkpoint != a.Checkpoint {
		t.Fatal(err, b.Roots)
	}
	c, err := Incremental(t.Context(), []string{d}, fixtureSlice(4), b.Checkpoint)
	if err != nil || !c.Roots[0].History.Exhausted || c.Roots[0].History.Logical != 12 {
		t.Fatal(err, c.Roots)
	}
}

func TestIncrementalExhaustedRollback(t *testing.T) {
	root := tree(t)
	roots := []string{root}
	o := fixtureSlice(10)
	first, err := Incremental(t.Context(), roots, o, "")
	if err != nil || !first.Roots[0].Complete || !first.Roots[0].History.Exhausted || first.Roots[0].History.Skipped != 0 {
		t.Fatal(err, first.Roots)
	}
	for _, mode := range []string{"final timeout", "canceled before turn"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ops := sliceFS()
			opts := o
			if mode == "final timeout" {
				opts.Entries = 1
				opts.DirectoryTimeout = 100 * time.Millisecond
				ops = stallSecondRootOpen(t, root)
			} else {
				cancel()
			}
			s, err := ops.run(ctx, roots, opts, first.Checkpoint)
			if err != nil {
				t.Fatal(err)
			}
			r := s.Roots[0]
			if r.Complete || r.Timeouts != 1 || r.Skipped != 1 || r.Entries != 0 ||
				r.History != first.Roots[0].History || s.Checkpoint != first.Checkpoint {
				t.Fatalf("history before %+v, after %+v, checkpoint changed %t", first.Roots[0].History, r, s.Checkpoint != first.Checkpoint)
			}
		})
	}
}

func TestIncrementalAncestorChange(t *testing.T) {
	for _, sub := range []string{"root", "nested"} {
		t.Run(sub, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			parent := root
			if sub == "nested" {
				parent += "/nested"
			}
			if err := os.MkdirAll(parent+"/child", 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(parent+"/child/trigger", nil, 0600); err != nil {
				t.Fatal(err)
			}
			ops := sliceFS()
			ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
				if name == "trigger" {
					if err := os.WriteFile(parent+"/late", []byte("x"), 0600); err != nil {
						return err
					}
				}
				return statChild(ctx, fd, name, st)
			}
			s, err := ops.run(t.Context(), []string{root}, fixtureSlice(20), "")
			if err != nil || s.Roots[0].Complete || s.Roots[0].Gaps["changed"] != 1 || s.Roots[0].History.Skipped != 1 {
				t.Fatal(err, s.Roots)
			}
			next, err := Incremental(t.Context(), []string{root}, fixtureSlice(20), s.Checkpoint)
			if err != nil || !next.Roots[0].Complete || next.Roots[0].Files != 2 {
				t.Fatal(err, next.Roots)
			}
		})
	}
}

func TestIncrementalSaturatedResume(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i := range cap(directorySlots) + 1 {
		dir := fmt.Sprintf("%s/%d", root, i)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/file", []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ops := sliceFS()
	release := make(chan struct{})
	var calls atomic.Int32
	ops.openDir = func(int, string, int) (int, error) {
		calls.Add(1)
		<-release
		return -1, unix.EIO
	}
	o := fixtureSlice(50)
	o.DirectoryTimeout = 100 * time.Millisecond
	s, err := ops.run(t.Context(), []string{root}, o, "")
	close(release)
	deadline := time.Now().Add(time.Second)
	for len(directorySlots) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err != nil || int(calls.Load()) != cap(directorySlots) || s.Roots[0].Timeouts != cap(directorySlots) || s.Roots[0].Gaps["workers_busy"] != 1 || s.Roots[0].Pending != 1 {
		t.Fatal(err, s.Roots)
	}
	next, err := Incremental(t.Context(), []string{root}, o, s.Checkpoint)
	if err != nil || next.Roots[0].Files != 1 || !next.Roots[0].History.Exhausted || next.Roots[0].Complete {
		t.Fatal(err, next.Roots)
	}
}

func TestIncrementalFailedStart(t *testing.T) {
	roots := []string{tree(t)}
	o := fixtureSlice(10)
	s, err := Incremental(t.Context(), roots, o, "")
	if err != nil || !s.Roots[0].Complete {
		t.Fatal(err, s.Roots)
	}
	ops := sliceFS()
	ops.openat = func(int, string, int, uint32) (int, error) { return -1, unix.EACCES }
	for range 2 {
		s, err = ops.run(t.Context(), roots, o, s.Checkpoint)
		if err != nil || s.Roots[0].Permission != 1 || s.Roots[0].Pending != 1 || s.Roots[0].History.Exhausted {
			t.Fatal(err, s.Roots)
		}
	}
	if err := os.WriteFile(roots[0]+"/.claude/private-name", []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err = Incremental(t.Context(), roots, o, s.Checkpoint)
	if err != nil || !s.Roots[0].History.Compared || !s.Roots[0].History.Changed || s.Roots[0].Logical != 14 {
		t.Fatal(err, s.Roots)
	}
}

func TestIncrementalUnstableErrors(t *testing.T) {
	root := tree(t)
	ops := sliceFS()
	ops.statChild = func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
		switch name {
		case "private-name":
			if err := os.WriteFile(root+"/late", nil, 0600); err != nil {
				return err
			}
			return unix.EACCES
		case ".claude":
			return unix.EIO
		}
		return statChild(ctx, fd, name, st)
	}
	s, err := ops.run(t.Context(), []string{root}, fixtureSlice(10), "")
	if err != nil || s.Roots[0].Permission != 1 || s.Roots[0].Errors != 2 || s.Roots[0].Gaps["changed"] != 1 || s.Roots[0].Skipped != 3 || s.Roots[0].Files != 0 {
		t.Fatal(err, s.Roots)
	}
}

func TestIncrementalFinalTimeoutIsolation(t *testing.T) {
	root := tree(t)
	o := fixtureSlice(20)
	o.DirectoryTimeout = 100 * time.Millisecond
	ops := sliceFS()
	release := make(chan struct{})
	defer close(release)
	var visits atomic.Int32
	ops.openat = func(fd int, name string, flags int, mode uint32) (int, error) {
		// Both fixtures end in build. Stall the first root's final check.
		if name == filepath.Base(root) && visits.Add(1) == 3 {
			<-release
		}
		return unix.Openat(fd, name, flags, mode)
	}
	s, err := ops.run(t.Context(), []string{root, tree(t)}, o, "")
	if err != nil || s.Roots[0].Timeouts != 1 || s.Roots[0].Files != 0 || !s.Roots[1].Complete {
		t.Fatal(err, s.Roots)
	}
}

func TestIncrementalAncestorTimeout(t *testing.T) {
	root := tree(t)
	if err := os.Mkdir(root+"/.claude/child", 0700); err != nil {
		t.Fatal(err)
	}
	ops := sliceFS()
	release := make(chan struct{})
	defer close(release)
	var visits atomic.Int32
	ops.openDir = func(fd int, name string, flags int) (int, error) {
		if name == ".claude" && visits.Add(1) == 3 {
			<-release
			return -1, unix.EIO
		}
		return openChild(fd, name, flags)
	}
	o := fixtureSlice(20)
	o.Budget = 400 * time.Millisecond
	s, err := ops.run(t.Context(), []string{root}, o, "")
	if err != nil || s.TimedOut || s.Roots[0].Complete || s.Roots[0].Timeouts != 1 || s.Roots[0].History.Files != 2 {
		t.Fatal(err, s.Roots)
	}
}

func TestIncrementalAncestorRestart(t *testing.T) {
	root := tree(t)
	roots := []string{root}
	// The root reaches EOF before the last entry consumes the slice.
	first, err := Incremental(t.Context(), roots, fixtureSlice(3), "")
	if err != nil || first.Roots[0].Pending != 1 {
		t.Fatal(err, first.Roots)
	}
	if err := os.WriteFile(root+"/late", []byte("added"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := Incremental(t.Context(), roots, fixtureSlice(10), first.Checkpoint)
	if err != nil || next.Roots[0].Gaps["changed"] != 1 || !next.Roots[0].History.Exhausted || next.Roots[0].History.Files != 2 || next.Roots[0].Files != 0 {
		t.Fatal(err, next.Roots)
	}
}
