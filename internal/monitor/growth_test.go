package monitor

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const mib = 1 << 20

// writeRandom creates a file of n bytes of incompressible data, so its
// allocated size is known.
func writeRandom(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func within1pct(got, want int64) bool {
	d := got - want
	if d < 0 {
		d = -d
	}
	return float64(d) <= 0.01*float64(want)
}

// known is the fixture's known allocation: the file contents written plus
// the allocated blocks of the listed directories, symlinks and other entries,
// which differ by filesystem (about 0 on APFS, 4 KiB per directory on ext4).
func known(t *testing.T, contents int64, entries ...string) int64 {
	t.Helper()
	total := contents
	for _, e := range entries {
		var st unix.Stat_t
		if err := unix.Lstat(e, &st); err != nil {
			t.Fatal(err)
		}
		total += int64(st.Blocks) * 512
	}
	return total
}

func measure(t *testing.T, root, pattern string) GrowthResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return MeasureGrowth(ctx, root, pattern)
}

// FR-032, SC-006: allocated size within ±1% of the fixture's known blocks.
func TestGrowthAllocatedSize(t *testing.T) {
	root := t.TempDir()
	for i := 0; i < 4; i++ {
		writeRandom(t, filepath.Join(root, "a", "f"+string(rune('0'+i))), mib)
		writeRandom(t, filepath.Join(root, "b", "deep", "g"+string(rune('0'+i))), mib)
	}
	r := measure(t, root, "")
	if r.Status != "" || !within1pct(r.Size, 8*mib) {
		t.Fatalf("result = %+v, want ~%d bytes", r, 8*mib)
	}
	if len(r.Subdirs) != 0 {
		t.Fatalf("subdirs without a pattern: %+v", r.Subdirs)
	}
}

func TestGrowthPatternSubdirs(t *testing.T) {
	root := t.TempDir()
	writeRandom(t, filepath.Join(root, "node_a_cache", "x"), 2*mib)
	writeRandom(t, filepath.Join(root, "node_b_cache", "deep", "y"), mib)
	writeRandom(t, filepath.Join(root, "other", "z"), mib)
	writeRandom(t, filepath.Join(root, "node_file_cache"), mib) // a file, not a subdirectory
	r := measure(t, root, "node_*_cache")
	if r.Status != "" || !within1pct(r.Size, 5*mib) {
		t.Fatalf("total = %+v", r)
	}
	got := map[string]int64{}
	for _, s := range r.Subdirs {
		got[s.Name] = s.Size
	}
	if len(got) != 2 || !within1pct(got["node_a_cache"], 2*mib) || !within1pct(got["node_b_cache"], mib) {
		t.Fatalf("subdirs = %+v", r.Subdirs)
	}
}

func TestGrowthHardLinkCountedOnce(t *testing.T) {
	root := t.TempDir()
	f := filepath.Join(root, "a", "data")
	writeRandom(t, f, 2*mib)
	for _, l := range []string{filepath.Join(root, "a", "link1"), filepath.Join(root, "b", "link2")} {
		os.MkdirAll(filepath.Dir(l), 0o755)
		if err := os.Link(f, l); err != nil {
			t.Fatal(err)
		}
	}
	r := measure(t, root, "*")
	want := known(t, 2*mib, root, filepath.Join(root, "a"), filepath.Join(root, "b"))
	if r.Status != "" || !within1pct(r.Size, want) {
		t.Fatalf("hard-linked file counted more than once: %+v (want ~%d)", r, want)
	}
	var sum int64
	for _, s := range r.Subdirs {
		sum += s.Size
	}
	if !within1pct(sum, 2*mib) {
		t.Fatalf("subdir attribution counts the link twice: %+v", r.Subdirs)
	}
}

func TestGrowthSymlinkRootIsError(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	writeRandom(t, filepath.Join(real, "x"), mib)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if r := measure(t, link, ""); r.Status != GrowthError || r.Size != 0 {
		t.Fatalf("symlink root = %+v, want error", r)
	}
}

func TestGrowthSymlinksNotFollowed(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	writeRandom(t, filepath.Join(outside, "big"), 4*mib)
	root := filepath.Join(dir, "root")
	writeRandom(t, filepath.Join(root, "own", "f"), mib)
	if err := os.Symlink(outside, filepath.Join(root, "own", "to-outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "big"), filepath.Join(root, "file-link")); err != nil {
		t.Fatal(err)
	}
	// A symlinked subdirectory matched by the pattern is skipped.
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	r := measure(t, root, "*")
	want := known(t, mib, root, filepath.Join(root, "own"), filepath.Join(root, "own", "to-outside"),
		filepath.Join(root, "file-link"), filepath.Join(root, "linked"))
	// A followed link would add at least the 4 MiB outside file.
	if r.Status != "" || !within1pct(r.Size, want) || r.Size >= want+mib {
		t.Fatalf("followed a symlink: %+v (want ~%d)", r, want)
	}
	for _, s := range r.Subdirs {
		if s.Name == "linked" {
			t.Fatalf("symlinked subdirectory measured: %+v", r.Subdirs)
		}
	}
	if len(r.Subdirs) != 1 || r.Subdirs[0].Name != "own" {
		t.Fatalf("subdirs = %+v", r.Subdirs)
	}
}

// Another filesystem is skipped. The walker's stat seam reports a different
// device for one directory, as a mount point would.
func TestGrowthOtherDeviceSkipped(t *testing.T) {
	root := t.TempDir()
	writeRandom(t, filepath.Join(root, "local", "f"), mib)
	writeRandom(t, filepath.Join(root, "mnt", "g"), 4*mib)
	orig := growthFstatat
	t.Cleanup(func() { growthFstatat = orig })
	growthFstatat = func(dirfd int, name string, st *unix.Stat_t) error {
		err := orig(dirfd, name, st)
		if err == nil && name == "mnt" {
			st.Dev++
		}
		return err
	}
	r := measure(t, root, "*")
	want := known(t, mib, root, filepath.Join(root, "local"))
	if r.Status != "" || !within1pct(r.Size, want) || r.Size >= want+mib {
		t.Fatalf("crossed to another device: %+v (want ~%d)", r, want)
	}
	for _, s := range r.Subdirs {
		if s.Name == "mnt" {
			t.Fatalf("other-device subdirectory listed: %+v", r.Subdirs)
		}
	}
}

// A real second filesystem, when the test environment names one
// (AGENT_REAPER_TEST_MOUNT: a directory inside a disposable tree whose child
// is a mount point of another filesystem).
func TestGrowthOtherDeviceReal(t *testing.T) {
	root := os.Getenv("AGENT_REAPER_TEST_MOUNT")
	if root == "" {
		t.Skip("no second filesystem available to the test (set AGENT_REAPER_TEST_MOUNT to a disposable tree containing a mount point); covered by TestGrowthOtherDeviceSkipped")
	}
	var rootSt unix.Stat_t
	if err := unix.Lstat(root, &rootSt); err != nil {
		t.Fatal(err)
	}
	r := measure(t, root, "*")
	if r.Status != "" {
		t.Fatalf("result = %+v", r)
	}
	for _, s := range r.Subdirs {
		var st unix.Stat_t
		if unix.Lstat(filepath.Join(root, s.Name), &st) == nil && st.Dev != rootSt.Dev {
			t.Fatalf("other-filesystem subdirectory %s measured", s.Name)
		}
	}
}

func TestGrowthUnreadableSubdirIsDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read mode-000 directories")
	}
	root := t.TempDir()
	writeRandom(t, filepath.Join(root, "ok", "f"), mib)
	locked := filepath.Join(root, "ok", "locked")
	writeRandom(t, filepath.Join(locked, "g"), mib)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	r := measure(t, root, "*")
	if r.Status != GrowthDenied || r.Size != 0 || len(r.Subdirs) != 0 {
		t.Fatalf("unreadable subdirectory = %+v, want denied and no partial size", r)
	}
}

func TestGrowthMissingRootIsAbsent(t *testing.T) {
	if r := measure(t, filepath.Join(t.TempDir(), "nope"), ""); r.Status != GrowthAbsent {
		t.Fatalf("missing root = %+v", r)
	}
}

func TestGrowthRootNotDirectoryIsError(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	writeRandom(t, f, 10)
	if r := measure(t, f, ""); r.Status != GrowthError {
		t.Fatalf("file root = %+v", r)
	}
}

func TestGrowthDeadlineIsTimeout(t *testing.T) {
	root := t.TempDir()
	p := root
	for i := 0; i < 50; i++ {
		p = filepath.Join(p, "d")
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if r := MeasureGrowth(ctx, root, ""); r.Status != GrowthTimeout || r.Size != 0 {
		t.Fatalf("expired deadline = %+v", r)
	}
}

func TestGrowthVanishingEntriesTolerated(t *testing.T) {
	root := t.TempDir()
	writeRandom(t, filepath.Join(root, "keep", "f"), mib)
	writeRandom(t, filepath.Join(root, "keep", "gone"), mib)
	writeRandom(t, filepath.Join(root, "gonedir", "h"), mib)
	orig, origOpen := growthFstatat, growthOpenDir
	t.Cleanup(func() { growthFstatat, growthOpenDir = orig, origOpen })
	growthFstatat = func(dirfd int, name string, st *unix.Stat_t) error {
		if name == "gone" {
			unix.Unlinkat(dirfd, name, 0)
		}
		return orig(dirfd, name, st)
	}
	growthOpenDir = func(dirfd int, name string) (int, error) {
		if name == "gonedir" {
			os.RemoveAll(filepath.Join(root, "gonedir"))
		}
		return origOpen(dirfd, name)
	}
	r := measure(t, root, "")
	want := known(t, mib, root, filepath.Join(root, "keep"))
	if r.Status != "" || !within1pct(r.Size, want) {
		t.Fatalf("vanishing entries = %+v (want ~%d)", r, want)
	}
}

// No regular file (or FIFO) is ever opened: only directories are.
func TestGrowthOpensDirectoriesOnly(t *testing.T) {
	root := t.TempDir()
	writeRandom(t, filepath.Join(root, "d", "f"), mib)
	if err := unix.Mkfifo(filepath.Join(root, "d", "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(root, "d", "unreadable")
	writeRandom(t, secret, mib)
	os.Chmod(secret, 0)
	var mu sync.Mutex
	var opened []string
	orig := growthOpenDir
	t.Cleanup(func() { growthOpenDir = orig })
	growthOpenDir = func(dirfd int, name string) (int, error) {
		fd, err := orig(dirfd, name)
		if err == nil {
			var st unix.Stat_t
			if unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT != unix.S_IFDIR {
				mu.Lock()
				opened = append(opened, name)
				mu.Unlock()
			}
		}
		return fd, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r := MeasureGrowth(ctx, root, "")
	want := known(t, 2*mib, root, filepath.Join(root, "d"), filepath.Join(root, "d", "fifo"))
	if r.Status != "" || !within1pct(r.Size, want) {
		t.Fatalf("result = %+v (want ~%d)", r, want)
	}
	if len(opened) > 0 {
		t.Fatalf("opened non-directories: %v", opened)
	}
}

// A directory replaced by a symbolic link between stat and open is not
// followed (O_NOFOLLOW).
func TestGrowthDirSwappedForSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	writeRandom(t, filepath.Join(outside, "big"), 4*mib)
	root := filepath.Join(dir, "root")
	writeRandom(t, filepath.Join(root, "swap", "f"), mib)
	writeRandom(t, filepath.Join(root, "keep", "f"), mib)
	orig := growthOpenDir
	t.Cleanup(func() { growthOpenDir = orig })
	growthOpenDir = func(dirfd int, name string) (int, error) {
		if name == "swap" {
			os.RemoveAll(filepath.Join(root, "swap"))
			os.Symlink(outside, filepath.Join(root, "swap"))
		}
		fd, err := orig(dirfd, name)
		if name == "swap" && err == nil {
			t.Errorf("opened a symlink as a directory")
		}
		if name == "swap" && !errors.Is(err, syscall.ELOOP) && !errors.Is(err, syscall.ENOTDIR) {
			t.Logf("swap open error: %v", err)
		}
		return fd, err
	}
	r := measure(t, root, "")
	if r.Status != "" || r.Size > 2*mib+mib/10 {
		t.Fatalf("followed a swapped symlink: %+v", r)
	}
}
