package hygiene

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/policy"
	"golang.org/x/sys/unix"
)

func tree(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Give both groups explicit hints, independent of the host's TMPDIR.
	d = filepath.Join(d, "build")
	if err = os.MkdirAll(d+"/.claude", 0700); err != nil {
		t.Fatal(err)
	}
	for p, data := range map[string]string{"private-name": "ordinary", ".claude/private-name": "tool"} {
		if err = os.WriteFile(d+"/"+p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return d
}
func TestSweepCoverage(t *testing.T) {
	d := tree(t)
	limits := Limits{Entries: 10, Depth: 3, Budget: time.Second}
	scan := func() Inventory { return Sweep(context.Background(), []string{d}, limits).Roots[0] }
	a := scan()
	if !a.Complete || a.Logical != 12 || a.Files != 2 || a.Total == 0 || len(a.Largest) != 2 || len(a.Groups) != 2 || a.Largest[0].Attribution.Agent != "unknown" {
		t.Fatalf("%+v", a)
	}
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), "private-name") || strings.Contains(string(b), d) {
		t.Fatal("path exposed")
	}
	limits.Depth = 1
	if scan().Gaps["depth"] == 0 {
		t.Fatal("depth")
	}
	limits.Depth = 3
	limits.Entries = 1
	if x := scan(); x.Complete || x.Entries != 1 || x.Gaps["entries"] == 0 {
		t.Fatal(x)
	}
	limits.Entries = 10
	if err := os.Link(d+"/private-name", d+"/other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(d, d+"/cycle"); err != nil {
		t.Fatal(err)
	}
	if x := scan(); x.Complete || x.Logical != 12 || x.Gaps["link"] != 1 || x.Gaps["hardlink"] == 0 {
		t.Fatal(x)
	}
	if x := Sweep(context.Background(), []string{d + "/cycle/.claude"}, limits).Roots[0]; x.Complete || x.Files != 0 {
		t.Fatal(x)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Sweep(ctx, []string{d}, limits).Roots[0].Complete {
		t.Fatal("cancel")
	}
}

func TestSweepTriggers(t *testing.T) {
	full := Inventory{Total: 100, Available: 0, CapacityKnown: true}
	if !full.trigger(Limits{BelowBytes: 1}) {
		t.Fatal("zero available bytes must trigger a one-byte threshold")
	}

	for _, tc := range []struct {
		free int64
		tier string
		scan bool
	}{{4, "critical", true}, {14, "warning", true}, {20, "ok", false}} {
		r := Inventory{Total: 100, Available: tc.free, CapacityKnown: true}
		if scan := r.trigger(Limits{Pressure: "warning"}); scan != tc.scan || r.Tier != tc.tier {
			t.Fatal(r)
		}
		if r.trigger(Limits{Pressure: "critical"}) != (tc.tier == "critical") {
			t.Fatal(r)
		}
		if r.trigger(Limits{BelowBytes: tc.free}) {
			t.Fatal("strict boundary")
		}
	}
}
func TestSweepProtectedAndBounded(t *testing.T) {
	d := tree(t)
	if err := os.MkdirAll(d+"/.git/objects", 0700); err != nil {
		t.Fatal(err)
	}
	l := Limits{Depth: 10, Entries: 2, Budget: time.Second}
	s := Sweep(context.Background(), []string{d, d + "/.git/objects", d}, l)
	if s.Roots[1].Gaps["protected"] == 0 || s.Roots[2].Entries != 0 || s.Roots[2].Complete {
		t.Fatal(s)
	}
	l.Budget = time.Nanosecond
	if !Sweep(context.Background(), []string{d}, l).TimedOut {
		t.Fatal("timeout")
	}
}
func TestSweepAttributionJoin(t *testing.T) {
	d := tree(t)
	l := Limits{Depth: 10, Entries: 10, Budget: time.Second}
	r := Sweep(context.Background(), []string{d}, l).Roots[0]
	id := r.Largest[0].ID
	r.Attribute([]Observation{{Target: id, Agent: "a", Project: "b", Session: "c", RecordProcess: "p", LiveProcess: "p", HandleTarget: id, At: r.At}})
	if r.Largest[0].Attribution.Confidence != "corroborated" || r.Largest[1].Attribution.Confidence != "unknown" {
		t.Fatal(r)
	}
}

func TestSweepMountBoundary(t *testing.T) {
	d := tree(t)
	f, err := os.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var base unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &base); err != nil {
		t.Fatal(err)
	}
	r := Inventory{Complete: true, Groups: make(map[string]int64)}
	left := 10
	w := walk{ctx: t.Context(), left: &left, seen: make(map[string]bool), report: &r,
		statChild: func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
			// Model RESOLVE_NO_XDEV on both the file and directory in tree.
			if err := unix.Fstatat(fd, name, st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Dev != base.Dev {
				t.Fatalf("expected same-device fixture: %v", err)
			}
			return unix.EXDEV
		},
	}
	w.dir(f, base, 3, "ordinary-or-unknown", false)
	if r.Complete || r.Gaps["mount"] != 2 || r.Entries != 2 || r.Files != 0 || len(r.Largest) != 0 {
		t.Fatal(r)
	}
}

func TestSweepEmptyRootRequiresChildLookup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	limits := Limits{Depth: 1, Entries: 1, Budget: time.Second}
	before, validPin := BeginReview(t.Context(), root, limits)
	if validPin == nil {
		t.Fatal(before)
	}
	defer validPin.Close()
	if r := before.Roots[0]; !r.Complete || r.Entries != 0 {
		t.Fatal(r)
	}

	ops := sweepFS{
		openat:  unix.Openat,
		fstatfs: unix.Fstatfs,
		statChild: func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
			if name != "." {
				t.Fatalf("unexpected lookup %q in empty root", name)
			}
			// Model a kernel without openat2.
			return unix.ENOSYS
		},
	}
	left := limits.Entries
	pin := &ReviewRoot{path: root}
	r := ops.inventory(t.Context(), root, limits, &left, nil, pin)
	if pin.file != nil {
		defer pin.Close()
	}
	if r.Complete || r.Gaps["mount"] != 1 || pin.file != nil || r.Entries != 0 || left != 1 {
		t.Fatalf("pin=%v left=%d inventory=%+v", pin.file != nil, left, r)
	}
}

func TestSweepReviewPin(t *testing.T) {
	d := tree(t)
	before, pin := BeginReview(t.Context(), d, Limits{Entries: 10, Depth: 3, Budget: time.Second})
	if pin == nil {
		t.Fatal(before)
	}
	defer pin.Close()
	var st unix.Stat_t
	if unix.Fstat(int(pin.file.Fd()), &st) != nil || identity(st) != before.Roots[0].Identity {
		t.Fatal("preview inode must remain open through review")
	}
}

type stalledDirectory struct {
	*os.File
	closed chan error
}

func (d *stalledDirectory) Close() error {
	time.Sleep(time.Second)
	err := d.File.Close()
	d.closed <- err
	return err
}

func TestSweepStalledPinClose(t *testing.T) {
	f, err := os.Open(tree(t))
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		d := &stalledDirectory{f, make(chan error, 1)}
		pin := &ReviewRoot{file: d}
		start := time.Now()
		if err := pin.Close(); err != context.DeadlineExceeded {
			t.Errorf("close returned %v", err)
		}
		if elapsed := time.Since(start); elapsed != 100*time.Millisecond {
			t.Errorf("waited %v for stalled close", elapsed)
		}
		select {
		case err := <-d.closed:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("directory close never finished")
		}
	})
}

func TestSweepClosedReview(t *testing.T) {
	l := Limits{Entries: 10, Depth: 3, Budget: time.Second}
	_, pin := BeginReview(t.Context(), tree(t), l)
	if pin == nil {
		t.Fatal("missing pin")
	}
	if err := pin.Close(); err != nil {
		t.Fatal(err)
	}
	if r := pin.Remeasure(t.Context(), l).Roots[0]; r.Entries != 0 || r.Gaps["changed"] == 0 {
		t.Fatal(r)
	}
}

func TestSweepReviewMountReplacement(t *testing.T) {
	l := Limits{Entries: 10, Depth: 3, Budget: time.Second}
	_, pin := BeginReview(t.Context(), tree(t), l)
	if pin == nil {
		t.Fatal("missing pin")
	}
	defer pin.Close()
	// Model a bind mount of the original directory at the same path.
	// Only the mount ID differs. Device and inode still match.
	pin.key.mount++
	r := pin.Remeasure(t.Context(), l).Roots[0]
	if r.Gaps["changed"] == 0 || r.CapacityKnown || r.Entries != 0 {
		t.Fatal(r)
	}
}

func TestSweepCapacityObservation(t *testing.T) {
	root := tree(t)
	left := 10
	start := time.Now()
	r := sweepFS{openat: unix.Openat, fstatfs: unix.Fstatfs, statChild: statChild}.inventory(t.Context(), root, Limits{Depth: 3}, &left, nil, nil)
	if !r.Complete || r.CapacityAt.Before(start) || r.CapacityAt.After(time.Now()) || !r.At.IsZero() {
		t.Fatalf("capacity must be recorded before scan completion: %+v", r)
	}
}

func TestSweepNestedProject(t *testing.T) {
	d := tree(t)
	project := d + "/dev/project"
	if err := os.MkdirAll(project+"/proc/sys", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(project+"/proc/sys/example", []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	s := Sweep(t.Context(), []string{d, project}, Limits{Entries: 20, Depth: 8, Budget: time.Second})
	for i, want := range []int64{16, 4} {
		if r := s.Roots[i]; !r.Complete || r.Logical != want {
			t.Errorf("root %d: %+v", i, r)
		}
	}
}

func TestSweepReservedTrees(t *testing.T) {
	// Classify paths without opening any host directories.
	for _, name := range []string{"dev", "proc", "sys"} {
		for _, path := range []string{"/" + name, "/" + name + "/child"} {
			if rootGroup(path) != "protected" {
				t.Errorf("unprotected root %s", path)
			}
		}
		if group("ordinary-or-unknown", name, true) != "protected" {
			t.Errorf("unprotected child of /: %s", name)
		}
	}
}

func TestSweepEntryLimitAcrossRoots(t *testing.T) {
	d := tree(t)
	empty := d + "/empty"
	if err := os.Mkdir(empty, 0700); err != nil {
		t.Fatal(err)
	}
	// The first root contains exactly one file. Even checking for EOF
	// would require a read beyond the shared limit.
	s := Sweep(t.Context(), []string{d + "/.claude", empty, d}, Limits{Depth: 3, Entries: 1, Budget: time.Second})
	if s.TimedOut || len(s.Roots) != 3 {
		t.Fatal(s)
	}
	for i, want := range []int{1, 0, 0} {
		r := s.Roots[i]
		if r.Complete || r.Gaps["entries"] != 1 || r.Entries != want || r.Files != want {
			t.Errorf("root %d: %+v", i, r)
		}
	}
}

func walkSweepFixture(t *testing.T, d string, left int, atRoot bool) (*os.File, Inventory) {
	t.Helper()
	f, err := os.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	var base unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &base); err != nil {
		t.Fatal(err)
	}
	r := Inventory{Complete: true, Groups: make(map[string]int64)}
	w := walk{ctx: t.Context(), left: &left, seen: make(map[string]bool), report: &r, statChild: statChild}
	w.dir(f, base, 5, "ordinary-or-unknown", atRoot)
	return f, r
}

func TestSweepEntryLimitOnReturn(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(d, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	f, r := walkSweepFixture(t, d, 1, false)
	if names, err := f.Readdirnames(1); err != nil || len(names) != 1 {
		t.Fatalf("expected unread sibling, got %v, %v", names, err)
	}
	if r.Complete || r.Gaps["entries"] != 1 || r.Entries != 1 {
		t.Fatal(r)
	}
}

func TestSweepVolumes(t *testing.T) {
	d := tree(t)
	if err := os.MkdirAll(d+"/Volumes/volumes", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(d+"/Volumes/volumes/file", []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	l := Limits{Depth: 5, Entries: 20, Budget: time.Second}
	s := Sweep(t.Context(), []string{d, d + "/Volumes"}, l)
	for i, want := range []int64{16, 4} {
		if r := s.Roots[i]; !r.Complete || r.Logical != want {
			t.Errorf("root %d: %+v", i, r)
		}
	}
	// Model a walk starting at / with the same disposable directory.
	_, r := walkSweepFixture(t, d, l.Entries, true)
	if r.Gaps["protected"] != 1 || r.Logical != 12 {
		t.Fatal(r)
	}
}

func TestSweepCancelDuringRootLookup(t *testing.T) {
	root := filepath.Join(tree(t), ".claude")
	for _, component := range []string{"build", ".claude"} {
		t.Run(component, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var callsAfterCancel int
			ops := sweepFS{openat: func(fd int, name string, flags int, mode uint32) (int, error) {
				if ctx.Err() != nil {
					callsAfterCancel++
				}
				next, err := unix.Openat(fd, name, flags, mode)
				if name == component {
					cancel()
				}
				return next, err
			}}
			fd, err := ops.openRoot(ctx, root)
			if fd >= 0 {
				unix.Close(fd)
			}
			if err != context.Canceled || fd >= 0 || callsAfterCancel != 0 {
				t.Fatalf("fd=%d err=%v later lookups=%d", fd, err, callsAfterCancel)
			}
		})
	}
}

func TestSweepCancelDuringChildLookup(t *testing.T) {
	root := filepath.Join(tree(t), ".claude")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started, resume := make(chan struct{}), make(chan struct{})
	reopens := 0
	ops := sweepFS{
		fstatfs: unix.Fstatfs,
		openat: func(fd int, name string, flags int, mode uint32) (int, error) {
			if ctx.Err() != nil {
				reopens++
			}
			return unix.Openat(fd, name, flags, mode)
		},
		statChild: func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
			err := statChild(ctx, fd, name, st)
			if name == "." {
				return err
			}
			close(started)
			<-resume
			return err
		},
	}
	done := make(chan Inventory, 1)
	go func() {
		left := 10
		done <- ops.inventory(ctx, root, Limits{Depth: 3}, &left, nil, nil)
	}()
	select {
	case <-started:
	case r := <-done:
		t.Fatalf("lookup never started: %+v", r)
	}
	cancel()
	close(resume)
	r := <-done
	if reopens != 0 || r.Complete || r.Files != 0 || r.Gaps["timeout_or_cancel"] == 0 {
		t.Fatalf("later lookups=%d inventory=%+v", reopens, r)
	}
}

func TestSweepCancelDuringCapacity(t *testing.T) {
	root := tree(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probes := 0
	ops := sweepFS{
		openat: unix.Openat,
		fstatfs: func(fd int, fs *unix.Statfs_t) error {
			if err := unix.Fstatfs(fd, fs); err != nil {
				t.Fatal(err)
			}
			// Model a successful syscall returning after cancellation.
			cancel()
			return nil
		},
		statChild: func(ctx context.Context, fd int, name string, st *unix.Stat_t) error {
			probes++
			return unix.EIO
		},
	}
	left := 10
	pin := &ReviewRoot{path: root}
	r := ops.inventory(ctx, root, Limits{Depth: 3}, &left, nil, pin)
	if pin.file != nil {
		defer pin.Close()
	}
	if probes != 0 || r.Complete || r.Gaps["timeout_or_cancel"] != 1 || left != 10 || pin.file != nil {
		t.Fatalf("probes=%d left=%d pin=%v inventory=%+v", probes, left, pin.file != nil, r)
	}
}

// Model two statx mount IDs for one device and inode without mounting anything.
func TestTimelineBindRoots(t *testing.T) {
	r := Inventory{Identity: "7-2a", device: 7, mount: 10, Complete: true, CapacityKnown: true}
	target := policy.LossTarget{Path: "/first", Kind: "build"}
	a, _ := r.TimelineScope(target)
	r.mount++
	target.Path = "/second"
	b, _ := r.TimelineScope(target)
	if a.Root == "" || a.Root != b.Root || a.Stamp == b.Stamp {
		t.Fatal("lost physical identity or mount continuity", a, b)
	}
	r.excluded = []FileID{{Device: 7, Inode: 99}}
	c, _ := r.TimelineScope(target)
	if c.Root != b.Root || c.Stamp == b.Stamp {
		t.Fatal("state exclusion did not break continuity", b, c)
	}
	r.Identity = "7-2b"
	d, _ := r.TimelineScope(target)
	if d.Root == c.Root || d.Stamp == c.Stamp {
		t.Fatal("different roots collided", c, d)
	}
	r.gap("mount")
	if failed, _ := r.TimelineScope(target); failed.Root != "" || failed.Bytes != nil {
		t.Fatal("failed mount advertised a measured root", failed)
	}
}

func TestTimelineSightingsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		var seen Sightings
		first := FileID{Device: 1, Inode: 1}
		seen.add(ctx, first)
		time.Sleep(time.Second)
		seen.add(ctx, FileID{Device: 1, Inode: 2})
		files := seen.Presence()
		if obs, ok := files[first]; !ok || obs != (FileObservation{}) || len(files) != 1 {
			t.Fatal("late or missing sighting", files)
		}
	})
}

func TestTimelineMultipleExclusions(t *testing.T) {
	root := tree(t)
	var ids []FileID
	for _, name := range []string{"a", "b"} {
		dir := root + "/" + name
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dir+"/private", []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, fileID(st))
	}
	stamp := func(exclude []FileID, count int) string {
		t.Helper()
		inv, files := WatchInventory(t.Context(), root, 32, exclude, &Sightings{})
		s := inv.LossScope(policy.LossTarget{Path: root, Kind: "build"})
		if s.Bytes == nil || inv.Files != count || len(files) != count {
			t.Fatal("lost exclusions", inv, files)
		}
		return s.Stamp
	}
	both := stamp(ids, 2)
	if both == stamp(ids[:1], 3) || both == stamp(ids[1:], 3) || both != stamp([]FileID{ids[1], ids[0]}, 2) {
		t.Fatal("stamp must identify the set of skipped directories")
	}
}
