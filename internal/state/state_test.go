package state

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func privateDir(t *testing.T) string {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestOpenCreatesDefaultPrivate(t *testing.T) {
	d := filepath.Join(t.TempDir(), "parent", "agent-reaper")
	sd, err := Open(d, true)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(sd.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Fatalf("created %v", fi.Mode())
	}
}

func TestOpenNeverCreatesExplicit(t *testing.T) {
	d := filepath.Join(t.TempDir(), "missing")
	if _, err := Open(d, false); err == nil {
		t.Fatal("explicit missing state dir must not be created")
	}
	if _, err := os.Lstat(d); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("explicit state dir was created")
	}
}

func TestOpenRefusesUnsafe(t *testing.T) {
	base := t.TempDir()
	open := filepath.Join(base, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(open, false); err == nil {
		t.Error("group/world-accessible state dir must be refused")
	}
	target := privateDir(t)
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(link, false); err == nil {
		t.Error("symlinked state dir must be refused")
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(file, false); err == nil {
		t.Error("non-directory state path must be refused")
	}
	if _, err := Open("relative/path", false); err == nil {
		t.Error("relative state path must be refused")
	}
	// Foreign owner, simulated.
	orig := currentUID
	t.Cleanup(func() { currentUID = orig })
	currentUID = func() int { return os.Getuid() + 1 }
	if _, err := Open(privateDir(t), false); err == nil {
		t.Error("state dir owned by another user must be refused")
	}
}

func TestLockExclusiveAndRelease(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := sd.LockHeld(); err != nil || held {
		t.Fatalf("no lock file yet: held=%v err=%v", held, err)
	}
	if _, err := os.Lstat(filepath.Join(sd.Path, "lock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("LockHeld must never create the lock file")
	}
	l, err := sd.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sd.Lock(); !errors.Is(err, ErrBusy) {
		t.Fatalf("second exclusive lock: %v, want ErrBusy", err)
	}
	if held, err := sd.LockHeld(); err != nil || !held {
		t.Fatalf("held=%v err=%v while locked", held, err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if held, _ := sd.LockHeld(); held {
		t.Fatal("lock still held after release")
	}
	l2, err := sd.Lock()
	if err != nil {
		t.Fatalf("relock after release: %v", err)
	}
	_ = l2.Release()
	fi, err := os.Lstat(filepath.Join(sd.Path, "lock"))
	if err != nil || fi.Mode().Perm() != 0o600 || !fi.Mode().IsRegular() {
		t.Fatalf("lock file %v %v", fi, err)
	}
}

// Only <state>/lock is ever opened for locking (FR-023): a symlinked lock
// file is refused instead of locking whatever it points at.
func TestLockRefusesSymlink(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(t.TempDir(), "someone-elses.lock")
	if err := os.WriteFile(foreign, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, filepath.Join(sd.Path, "lock")); err != nil {
		t.Fatal(err)
	}
	if l, err := sd.Lock(); err == nil {
		_ = l.Release()
		t.Fatal("symlinked lock file must be refused")
	}
	if held, err := sd.LockHeld(); err == nil && held {
		t.Fatal("LockHeld followed a symlink")
	}
}

func TestLockAtUsesOpenDirectory(t *testing.T) {
	path := privateDir(t)
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := LockAt(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	original, err := Open(path+"-original", false)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := original.LockHeld(); err != nil || !held {
		t.Fatal("original directory unlocked", err)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		t.Fatal("locked replacement directory", entries, err)
	}
}

func TestLockRefusesReplacedDirectory(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	other := privateDir(t)
	if err := os.Rename(sd.Path, sd.Path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, sd.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := sd.LockHeld(); err == nil {
		t.Error("probed through replacement symlink")
	}
	if lock, err := sd.Lock(); err == nil {
		_ = lock.Release()
		t.Error("acquired lock through replacement symlink")
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatal("modified neighboring directory", entries, err)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	plans, err := sd.Subdir("plans")
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Lstat(plans); fi.Mode().Perm() != 0o700 {
		t.Fatalf("plans dir mode %v", fi.Mode())
	}
	if err := WriteFileAtomic(plans, "a.json", []byte(`{"x":1}`)); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(plans, "a.json"))
	if err != nil || string(b) != `{"x":1}` {
		t.Fatalf("read back %q %v", b, err)
	}
	if fi, _ := os.Lstat(filepath.Join(plans, "a.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v", fi.Mode())
	}
	if err := WriteFileAtomic(plans, "a.json", []byte(`{}`)); err == nil {
		t.Fatal("existing file must not be overwritten")
	}
	entries, _ := os.ReadDir(plans)
	if len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	if err := WriteFileAtomic(plans, "../escape.json", nil); err == nil {
		t.Fatal("names with separators must be refused")
	}
}

func TestWriteFileAtomicSyncFailure(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	orig := syncFile
	t.Cleanup(func() { syncFile = orig })
	syncFile = func(*os.File) error { return errors.New("injected flush failure") }
	if err := WriteFileAtomic(sd.Path, "b.json", []byte("x")); err == nil {
		t.Fatal("flush failure must be returned")
	}
	if _, err := os.Lstat(filepath.Join(sd.Path, "b.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("file must not be published when its flush failed")
	}
}

func TestFullSyncRealFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "s")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("data"); err != nil {
		t.Fatal(err)
	}
	if err := FullSync(f); err != nil {
		t.Fatalf("FullSync: %v", err)
	}
	if err := SyncDir(filepath.Dir(f.Name())); err != nil {
		t.Fatalf("SyncDir: %v", err)
	}
	if DurableMethod() == "" {
		t.Fatal("durable method must be named")
	}
}

// Pass-3 finding: state artifacts need exact modes (dirs 0700, files 0600).
func TestExactPrivateModes(t *testing.T) {
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(ro, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(ro, 0o500)
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	if _, err := Open(ro, false); err == nil {
		t.Error("0500 state dir accepted")
	}
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivateFile(f); err == nil {
		t.Error("0400 state file accepted")
	}
	_ = os.Chmod(f, 0o600)
	if err := CheckPrivateFile(f); err != nil {
		t.Errorf("0600 file refused: %v", err)
	}
}

// Pass-4 finding: creating a directory flushes its parent's entry.
func TestCreateFlushesParent(t *testing.T) {
	var flushed []string
	orig := syncParent
	t.Cleanup(func() { syncParent = orig })
	syncParent = func(d string) error { flushed = append(flushed, d); return nil }
	parent := t.TempDir()
	sd, err := Open(filepath.Join(parent, "agent-reaper"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sd.Subdir("plans"); err != nil {
		t.Fatal(err)
	}
	if len(flushed) != 2 || flushed[0] != parent || flushed[1] != sd.Path {
		t.Fatalf("flushed = %v, want [%s %s]", flushed, parent, sd.Path)
	}
	flushed = nil
	if _, err := sd.Subdir("plans"); err != nil || len(flushed) != 0 {
		t.Fatalf("existing subdir must not re-flush: %v %v", flushed, err)
	}
	syncParent = func(string) error { return errors.New("injected") }
	if _, err := Open(filepath.Join(t.TempDir(), "x"), true); err == nil {
		t.Fatal("parent flush failure must be returned")
	}
}

func TestReplaceFileAtomic(t *testing.T) {
	d := privateDir(t)
	if err := ReplaceFileAtomic(d, "head", []byte("1")); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFileAtomic(d, "head", []byte("2")); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(d, "head"))
	fi, _ := os.Lstat(filepath.Join(d, "head"))
	if string(b) != "2" || fi.Mode().Perm() != 0o600 {
		t.Fatalf("content %q mode %v", b, fi.Mode())
	}
	if entries, _ := os.ReadDir(d); len(entries) != 1 {
		t.Fatalf("leftover temp files: %v", entries)
	}
	orig := syncFile
	t.Cleanup(func() { syncFile = orig })
	syncFile = func(*os.File) error { return errors.New("injected") }
	if err := ReplaceFileAtomic(d, "head", []byte("3")); err == nil {
		t.Fatal("flush failure must be returned")
	}
	if b, _ := os.ReadFile(filepath.Join(d, "head")); string(b) != "2" {
		t.Fatalf("failed replace changed the file: %q", b)
	}
}

// Pass-6 finding: the lock probe applies the same privacy rule as Lock.
func TestLockHeldRejectsNonPrivateLockFile(t *testing.T) {
	sd, err := Open(privateDir(t), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sd.Path, "lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(filepath.Join(sd.Path, "lock"), 0o644)
	if _, err := sd.LockHeld(); err == nil {
		t.Fatal("non-private lock file probed without error")
	}
	if _, err := sd.Lock(); err == nil {
		t.Fatal("Lock accepted a non-private lock file")
	}
}

// Pass-11 finding: every newly created level of the state path is flushed.
func TestCreateFlushesEveryNewLevel(t *testing.T) {
	var flushed []string
	orig := syncParent
	t.Cleanup(func() { syncParent = orig })
	syncParent = func(d string) error { flushed = append(flushed, d); return nil }
	base := t.TempDir()
	target := filepath.Join(base, "a", "b", "agent-reaper")
	if _, err := Open(target, true); err != nil {
		t.Fatal(err)
	}
	want := []string{base, filepath.Join(base, "a"), filepath.Join(base, "a", "b")}
	if len(flushed) != len(want) {
		t.Fatalf("flushed %v, want %v", flushed, want)
	}
	for i := range want {
		if flushed[i] != want[i] {
			t.Fatalf("flushed %v, want %v", flushed, want)
		}
	}
	// Compare both ancestors with the same requested mode filtered by
	// this process's inherited umask. Never change the process-wide mask.
	control := filepath.Join(base, "control")
	if err := os.Mkdir(control, 0o755); err != nil {
		t.Fatal(err)
	}
	mode := func(path string) os.FileMode {
		t.Helper()
		fi, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.IsDir() {
			t.Fatalf("%s is not a directory", path)
		}
		return fi.Mode().Perm()
	}
	expected := mode(control)
	for _, ancestor := range want[1:] {
		if got := mode(ancestor); got != expected || got&0o022 != 0 {
			t.Fatalf("%s mode %o, want %o without group or other writes", ancestor, got, expected)
		}
	}
	if got := mode(target); got != 0o700 {
		t.Fatalf("state mode %o, want 0700", got)
	}
}

// Simulate a file bind without creating a mount. The real descriptor
// and name agree on owner, mode, link count, device and inode throughout.
func TestTimelineMountIsolation(t *testing.T) {
	defer func() { lookupMount = mountID }()
	for _, name := range []string{"events.db", "events.db-journal", "lock", "timeline"} {
		t.Run(name, func(t *testing.T) {
			parent := privateDir(t)
			dir, err := os.Open(parent)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			path := filepath.Join(parent, name)
			check := PrivateFileAttached
			if name == "timeline" {
				err = os.Mkdir(path, 0700)
				check = PrivateSubdirAttached
			} else {
				err = os.WriteFile(path, []byte("other state"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			lookupMount = mountID
			if !check(dir, file) {
				t.Fatal("ordinary child refused")
			}
			for _, tc := range []struct {
				opened, named uint64
			}{{2, 2}, {2, 1}, {1, 2}} {
				lookupMount = func(fd int, entry string, _ uint64) (uint64, error) {
					if fd == int(dir.Fd()) && entry == "" {
						return 1, nil
					}
					if entry == name {
						return tc.named, nil
					}
					return tc.opened, nil
				}
				if check(dir, file) {
					t.Fatalf("accepted crossing: %+v", tc)
				}
				if name == "lock" {
					if lock, err := LockAt(t.Context(), dir); err == nil {
						lock.Release()
						t.Fatal("locked through a bind mount")
					}
				}
			}
			lookupMount = func(int, string, uint64) (uint64, error) { return 0, os.ErrPermission }
			if check(dir, file) {
				t.Fatal("accepted missing mount identity")
			}
		})
	}
}
