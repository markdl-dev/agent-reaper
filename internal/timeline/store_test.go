package timeline

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
	"modernc.org/sqlite"
	lib "modernc.org/sqlite/lib"
)

func fixture(t *testing.T) *state.Dir {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(root+"/private", true)
	if err != nil {
		t.Fatal(err)
	}
	return sd
}
func frame(at time.Time) Frame { return Frame{At: at.UTC(), Boot: strings.Repeat("a", 32)} }
func TestTimelineStore(t *testing.T) {
	sd := fixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s := Store{Dir: sd}
	if _, err := s.Read(ctx); err == nil {
		t.Fatal("missing")
	}
	if names, _ := os.ReadDir(sd.Path); len(names) != 0 {
		t.Fatal("read created state")
	}
	s.space = func(*os.File) bool { return false }
	if got := s.Append(ctx, frame(now)); got != "low_disk" {
		t.Fatal(got)
	}
	if names, _ := os.ReadDir(sd.Path); len(names) != 0 {
		t.Fatal("low disk write")
	}
	s.space = nil
	lock, err := sd.Lock()
	if err != nil {
		t.Fatal(err)
	}
	if s.Append(ctx, frame(now)) != "busy" {
		t.Fatal("lock bypass")
	}
	lock.Release()
	for _, at := range []time.Time{now.Add(-25 * time.Hour), now.Add(-time.Minute), now} {
		if got := s.Append(ctx, frame(at)); got != "recorded" {
			t.Fatal(got)
		}
	}
	p := filepath.Join(sd.Path, "timeline", "events.db")
	b, err := os.ReadFile(p)
	if err != nil || !bytes.HasPrefix(b, []byte("SQLite format 3")) || len(b) > maxDB {
		t.Fatal("sqlite")
	}
	rows, err := (Store{Dir: sd}).Read(ctx)
	if err != nil || len(rows) != 2 || !rows[1].At.Equal(now) {
		t.Fatal(rows, err)
	}
	if s.Append(ctx, frame(now.Add(-time.Second))) == "recorded" {
		t.Fatal("rollback")
	}
	bad := frame(now.Add(time.Second))
	bad.Boot = "PRIVATE_SECRET"
	if s.Append(ctx, bad) == "recorded" {
		t.Fatal("invalid frame")
	}
	if after, _ := os.ReadFile(p); !bytes.Equal(b, after) {
		t.Fatal("unexpected mutation")
	}
}
func TestTimelineCustody(t *testing.T) {
	for _, name := range []string{"events.db", "events.db-journal", "events.db-wal", "events.db-shm", "unknown", "hard", "damage", "directory"} {
		t.Run(name, func(t *testing.T) {
			sd := fixture(t)
			victim := sd.Path + "/audit.jsonl"
			if err := os.WriteFile(victim, []byte("secret"), 0600); err != nil {
				t.Fatal(err)
			}
			dir := sd.Path + "/timeline"
			p := dir + "/events.db"
			if name != "directory" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			switch name {
			case "directory":
				err = os.Symlink(t.TempDir(), dir)
			case "hard":
				err = os.Link(victim, p)
			case "damage":
				err = os.WriteFile(p, []byte("broken"), 0600)
			default:
				err = os.Symlink(victim, dir+"/"+name)
			}
			if err != nil {
				t.Fatal(err)
			}
			s := Store{Dir: sd}
			if s.Append(t.Context(), frame(time.Now())) == "recorded" {
				t.Fatal("unsafe write")
			}
			if _, err := s.Read(t.Context()); err == nil {
				t.Fatal("unsafe read")
			}
			if b, _ := os.ReadFile(victim); string(b) != "secret" {
				t.Fatal("neighbor changed")
			}
		})
	}
}

func TestTimelineDatabasePrivacy(t *testing.T) {
	for _, change := range []string{"mode", "hard link"} {
		t.Run(change, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			now := time.Now().UTC()
			if got := s.Append(t.Context(), frame(now)); got != "recorded" {
				t.Fatal(got)
			}
			if rows, err := s.Read(t.Context()); err != nil || len(rows) != 1 {
				t.Fatal("unreadable fixture", err)
			}
			path := s.Dir.Path + "/timeline/events.db"
			if change == "mode" {
				if err := os.Chmod(path, 0644); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Link(path, s.Dir.Path+"/alias"); err != nil {
				t.Fatal(err)
			}
			checkDamagedDatabase(t, s, now)
		})
	}
}

func TestTimelineBounds(t *testing.T) {
	dir := fixture(t)
	s := Store{Dir: dir}
	now := time.Now().UTC()
	if s.Append(t.Context(), frame(now)) != "recorded" {
		t.Fatal("setup")
	}
	// A few virtual rows exercise the count bound using a small test limit.
	s.rows = 2
	for i := 1; i <= 3; i++ {
		if s.Append(t.Context(), frame(now.Add(time.Duration(i)*time.Second))) != "recorded" {
			t.Fatal(i)
		}
	}
	rows, err := s.Read(t.Context())
	if err != nil || len(rows) != 2 || !rows[0].At.Equal(now.Add(2*time.Second)) {
		t.Fatal(rows, err)
	}
	db := dir.Path + "/timeline/events.db"
	info, err := os.Lstat(db)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("db mode")
	}
	entries, _ := os.ReadDir(dir.Path + "/timeline")
	if len(entries) != 1 {
		t.Fatal("residual sidecar")
	}
	for _, sidecar := range []string{"-journal", "-shm", "-wal"} {
		p := db + sidecar
		if err := os.WriteFile(p, []byte("untrusted"), 0600); err != nil {
			t.Fatal(err)
		}
		if s.Append(t.Context(), frame(now.Add(time.Hour))) == "recorded" {
			t.Fatal("sidecar accepted")
		}
		if data, _ := os.ReadFile(p); string(data) != "untrusted" {
			t.Fatal("sidecar modified")
		}
	}
}

func TestTimelineInitAndSchema(t *testing.T) {
	sd := fixture(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(home+"/.sqliterc", []byte(".quit 99\n"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	s := Store{Dir: sd}
	if got := s.Append(t.Context(), frame(now)); got != "recorded" {
		t.Fatal(got)
	}
	dir := sd.Path + "/timeline"
	alterFixture(t, dir+"/events.db", "CREATE TABLE foreign_data(secret TEXT)")
	before, _ := os.ReadFile(dir + "/events.db")
	if got := s.Append(t.Context(), frame(now.Add(time.Minute))); got == "recorded" {
		t.Fatal("accepted unexpected schema")
	}
	if _, err := s.Read(t.Context()); err == nil {
		t.Fatal("unexpected schema readable")
	}
	after, _ := os.ReadFile(dir + "/events.db")
	if !bytes.Equal(before, after) {
		t.Fatal("unexpected schema modified")
	}
}

// Only fixture setup opens a database by pathname.
func alterFixture(t *testing.T, path, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestTimelineRefusesInconsistentEvidence(t *testing.T) {
	for name, corrupt := range map[string]func(*Frame){
		"duplicate volume": func(f *Frame) {
			f.Volumes = append(f.Volumes, Volume{1, digest(2), 999})
		},
		"missing volume":       func(f *Frame) { f.Alerts[0].Device++ },
		"at loss limit":        func(f *Frame) { f.Alerts[0].Lost = 2 << 30 },
		"below loss limit":     func(f *Frame) { f.Alerts[0].Lost = 1 },
		"overflowing loss":     func(f *Frame) { f.Alerts[0].Lost = math.MaxUint64 },
		"volume alongside gap": func(f *Frame) { f.Gaps = []string{"volume_gap"} },
		"false volume cap":     func(f *Frame) { f.Gaps = []string{"volumes_capped"} },
		"false alert cap":      func(f *Frame) { f.Gaps = []string{"alerts_capped"} },
		"tasks without source": func(f *Frame) { f.Gaps = []string{"no_task_source"} },
		"unavailable tasks":    func(f *Frame) { f.Gaps = []string{"task_unavailable"} },
		"unexpected scopes":    func(f *Frame) { f.Gaps = []string{"no_scopes"} },
		"false truncation":     func(f *Frame) { f.Gaps = []string{"changes_capped"} },
		"zero loss":            func(f *Frame) { f.Alerts[0].Lost = 0 },
		"linked after gap":     func(f *Frame) { f.Gaps = []string{"baseline", "sample_gap"} },
		"disappeared after gap": func(f *Frame) {
			f.Gaps = []string{"sample_gap"}
			c := &f.Changes[0]
			c.Link, c.Writer = 0, "unknown"
			c.Before, c.After, c.Delta = c.After, 0, -c.Delta
		},
		"file-only crossing": func(f *Frame) { f.FilesOnly = true },
		"file-only volume":   func(f *Frame) { f.FilesOnly = true; f.Alerts = nil },
		"duplicate crossing": func(f *Frame) {
			f.Alerts = append(f.Alerts, Crossing{digest(2), 1, f.Alerts[0].Start, 3 << 30})
		},
		"duplicate incident": func(f *Frame) {
			f.Volumes = append(f.Volumes, Volume{2, digest(2), 100})
			f.Alerts = append(f.Alerts, Crossing{f.Alerts[0].ID, 2, f.Alerts[0].Start, 3 << 30})
		},
		"wrong root": func(f *Frame) { f.Tasks[0].Root.Start-- },
		"linked ambiguous process": func(f *Frame) {
			other := f.Tasks[0]
			other.Task.Task = digest("other")
			f.Tasks = append(f.Tasks, other)
		},
		"missing root":        func(f *Frame) { f.Tasks[0].Lineage = f.Tasks[0].Lineage[:1] },
		"undeclared ancestor": func(f *Frame) { f.Tasks[0].Root = nil },
		"repeated PID": func(f *Frame) {
			e := &f.Tasks[0]
			e.Lineage = []Process{e.Process, e.Process, *e.Root}
		},
		"younger parent": func(f *Frame) {
			e := &f.Tasks[0]
			e.Lineage = []Process{e.Process, {35, 50}, *e.Root}
		},
		"self root": func(f *Frame) {
			f.Tasks[0].Root = &f.Tasks[0].Process
			f.Tasks[0].Lineage = f.Tasks[0].Lineage[:1]
		},
		"invalid physical root": func(f *Frame) { f.Scopes[0].Root = "raw-inode" },
		"conflicting physical roots": func(f *Frame) {
			alias := f.Scopes[0]
			alias.Slot, alias.Root = 2, digest("different")
			f.Scopes = append(f.Scopes, alias)
		},
		"physical root on two devices": func(f *Frame) {
			alias := f.Scopes[0]
			alias.Slot, alias.ID, alias.Device = 2, digest("alias"), 2
			f.Scopes = append(f.Scopes, alias)
		},
		"legacy scope ID on two devices": func(f *Frame) {
			f.Scopes[0].Root = ""
			alias := f.Scopes[0]
			alias.Slot, alias.Device = 2, 2
			f.Scopes = append(f.Scopes, alias)
		},
		"root on failed walk": func(f *Frame) {
			f.Scopes = append(f.Scopes, Scope{Slot: 2, Kind: "build", Gap: "timeout", Root: digest(1)})
		},
		"missing slot":    func(f *Frame) { f.Changes[0].Slot = 2 },
		"unmeasured slot": func(f *Frame) { f.Scopes[0] = Scope{Slot: 1, Kind: "temp", Gap: "timeout"} },
		"duplicate slot":  func(f *Frame) { f.Scopes = append(f.Scopes, f.Scopes[0]) },
		"wrong device":    func(f *Frame) { f.Changes[0].Device++ },
		"allocation exceeds slot": func(f *Frame) {
			c := &f.Changes[0]
			c.Before, c.After, c.Delta = 4096, 8192, 4096
		},
		"combined allocations exceed slot": func(f *Frame) {
			c := f.Changes[0]
			c.File = digest("other")
			f.Changes = append(f.Changes, c)
		},
		"allocation sum overflow": func(f *Frame) {
			*f.Scopes[0].Bytes = math.MaxInt64
			c := f.Changes[0]
			c.File, c.After, c.Delta = digest("other"), math.MaxInt64, math.MaxInt64
			f.Changes = append(f.Changes, c)
		},
		"duplicate file": func(f *Frame) {
			f.Changes = append(f.Changes, f.Changes[0])
		},
		"conflicting links across slots": func(f *Frame) {
			other := f.Tasks[0]
			other.Task.Task = digest(2)
			other.PID++
			other.Lineage = []Process{other.Process, *other.Root}
			f.Tasks = append(f.Tasks, other)
			scope, change := f.Scopes[0], f.Changes[0]
			scope.Slot, scope.ID = 2, digest(2)
			change.Slot, change.Link = 2, 2
			f.Scopes = append(f.Scopes, scope)
			f.Changes = append(f.Changes, change)
		},
		"unchanged allocation": func(f *Frame) {
			f.Changes[0].Before = f.Changes[0].After
			f.Changes[0].Delta = 0
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			f := frame(time.Now())
			id := digest(1)
			f.Volumes = []Volume{{1, id, 100}}
			f.Alerts = []Crossing{{id, 1, f.At.Add(-time.Minute), 3 << 30}}
			worker, root := Process{42, 45}, Process{20, 30}
			task := Task{Trigger: id, Task: id, Session: id, Actor: id, Project: id, Process: worker, Root: &root}
			f.Tasks = []Evidence{{Task: task, DescriptorAt: f.At, Lineage: []Process{worker, root}}}
			n := int64(4096)
			f.Scopes = []Scope{{Slot: 1, Kind: "temp", ID: id, Device: 1, Bytes: &n, Gap: "protected_excluded", Root: digest("root")}}
			f.Changes = []Change{{ObservedAt: f.At, Slot: 1, Device: 1, File: id, After: n, Delta: n, Link: 1, Writer: "writable_descriptor"}}
			if got := s.Append(t.Context(), f); got != "recorded" {
				t.Fatal(got)
			}
			corrupt(&f)
			raw, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			alterFixture(t, s.Dir.Path+"/timeline/events.db", "UPDATE events SET payload=?", raw)
			checkDamagedDatabase(t, s, f.At)
			if _, err := Query([]Frame{f}, ""); err == nil {
				t.Fatal("query accepted invalid frame")
			}
			f.At = f.At.Add(time.Second)
			if got := (Store{Dir: fixture(t)}).Append(t.Context(), f); got != "invalid" {
				t.Fatal("invalid append", got)
			}
		})
	}
}

func TestTimelineRefusesExtraPage(t *testing.T) {
	s := Store{Dir: fixture(t)}
	now := time.Now()
	if got := s.Append(t.Context(), frame(now)); got != "recorded" {
		t.Fatal(got)
	}
	p := s.Dir.Path + "/timeline/events.db"
	db, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Write(bytes.Repeat([]byte{0xab}, 4096))
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	checkDamagedDatabase(t, s, now)
}

func TestTimelineRefusesDamagedRows(t *testing.T) {
	for name, query := range map[string]string{
		"invalid frame":   "UPDATE events SET payload=CAST(replace(CAST(payload AS TEXT),'aaaa','zzzz') AS BLOB)",
		"malformed":       "UPDATE events SET payload=X'7B'",
		"noncanonical":    "UPDATE events SET payload=CAST(payload||' ' AS BLOB)",
		"wrong timestamp": "UPDATE events SET at=at+1",
		"wrong type":      "UPDATE events SET payload=CAST(payload AS TEXT)",
		"oversized":       "UPDATE events SET payload=zeroblob(4*1024*1024)",
	} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			now := time.Now()
			if got := s.Append(t.Context(), frame(now)); got != "recorded" {
				t.Fatal(got)
			}
			p := s.Dir.Path + "/timeline/events.db"
			alterFixture(t, p, query)
			checkDamagedDatabase(t, s, now)
		})
	}
}

func checkDamagedDatabase(t *testing.T, s Store, now time.Time) {
	t.Helper()
	p := s.Dir.Path + "/timeline/events.db"
	before, err := os.ReadFile(p)
	if err != nil || len(before) > maxDB {
		t.Fatal("bad fixture", err)
	}
	if _, err := s.Read(t.Context()); err == nil {
		t.Error("read damaged database")
	}
	if got := s.Append(t.Context(), frame(now.Add(25*time.Hour))); got == "recorded" {
		t.Error("pruned damaged database")
	}
	if names, err := os.ReadDir(filepath.Dir(p)); err != nil || len(names) != 1 {
		t.Fatal("unexpected sidecar", names, err)
	}
	if after, err := os.ReadFile(p); err != nil || !bytes.Equal(before, after) {
		t.Fatal("changed damaged database")
	}
}

func TestTimelineHeapLimit(t *testing.T) {
	err := withSQLite(t.Context(), func(c *sql.Conn) error {
		var n int
		return c.QueryRowContext(t.Context(), "SELECT length(hex(zeroblob(?)))", heapLimit/2+1).Scan(&n)
	})
	var se *sqlite.Error
	if !errors.As(err, &se) || se.Code() != lib.SQLITE_NOMEM {
		t.Fatalf("expected SQLITE_NOMEM, got %v", err)
	}
}

func TestTimelineLockIsolation(t *testing.T) {
	for _, name := range []string{"symlink", "replacement"} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			root, other := s.Dir.Path, fixture(t).Path
			s.space = func(*os.File) bool {
				if err := os.Rename(root, root+"-original"); err != nil {
					t.Fatal(err)
				}
				replace := os.Rename
				if name == "symlink" {
					replace = os.Symlink
				}
				if err := replace(other, root); err != nil {
					t.Fatal(err)
				}
				return true
			}
			if got := s.Append(t.Context(), frame(time.Now())); got != "unsafe_state" {
				t.Errorf("append returned %q", got)
			}
			for _, p := range []string{root, root + "-original"} {
				if entries, err := os.ReadDir(p); err != nil || len(entries) != 0 {
					t.Fatalf("unexpected state in %s: %v %v", p, entries, err)
				}
			}
		})
	}
}

func TestTimelineHardlinkedLock(t *testing.T) {
	s := Store{Dir: fixture(t)}
	victim := fixture(t).Path + "/victim"
	if err := os.WriteFile(victim, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, s.Dir.Path+"/lock"); err != nil {
		t.Fatal(err)
	}
	if got := s.Append(t.Context(), frame(time.Now())); got != "unsafe_state" {
		t.Fatal(got)
	}
	if data, err := os.ReadFile(victim); err != nil || string(data) != "private" {
		t.Fatal("changed neighbor", err)
	}
	if _, err := os.Lstat(s.Dir.Path + "/timeline"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created directory with unsafe lock", err)
	}
}

func TestTimelineDetachedLock(t *testing.T) {
	s := Store{Dir: fixture(t)}
	now := time.Now()
	if got := s.Append(t.Context(), frame(now)); got != "recorded" {
		t.Fatal(got)
	}
	// Detach the lock during the final capacity check.
	ready := false
	s.beforeCommit = func() { ready = true }
	s.space = func(f *os.File) bool {
		if ready && f.Name() == s.Dir.Path+"/timeline" {
			if err := os.Rename(s.Dir.Path+"/lock", s.Dir.Path+"/moved"); err != nil {
				t.Fatal(err)
			}
		}
		return true
	}
	if got := s.Append(t.Context(), frame(now.Add(25*time.Hour))); got != "unsafe_state" {
		t.Fatal(got)
	}
	rows, err := s.Read(t.Context())
	if err != nil || len(rows) != 1 || !rows[0].At.Equal(now) {
		t.Fatal("lost expired row", rows, err)
	}
}

func TestTimelineCommitLock(t *testing.T) {
	for _, stage := range []string{"create", journal, database} {
		t.Run(stage, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			now := time.Now()
			path := s.Dir.Path + "/timeline/" + database
			var before []byte
			if stage != "create" {
				if got := s.Append(t.Context(), frame(now)); got != "recorded" {
					t.Fatal(got)
				}
				var err error
				before, err = os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
			}
			replaced := false
			s.syncFile = func(f *os.File) error {
				if err := f.Sync(); err != nil {
					return err
				}
				if stage != "create" && filepath.Base(f.Name()) != stage {
					return nil
				}
				if err := os.Rename(s.Dir.Path+"/lock", s.Dir.Path+"/detached"); err != nil {
					t.Fatal(err)
				}
				other, err := s.Dir.Lock()
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { other.Release() })
				replaced = true
				return nil
			}
			if got := s.Append(t.Context(), frame(now.Add(25*time.Hour))); !replaced || got == "recorded" {
				t.Fatalf("replacement=%t, append=%s", replaced, got)
			}
			if held, err := s.Dir.LockHeld(); err != nil || !held {
				t.Fatal("replacement lock lost", err)
			}
			if stage == "create" {
				return
			}
			if b, err := os.ReadFile(path + "-journal"); err != nil || !bytes.Equal(b, before) {
				t.Fatal("lost recovery image", err)
			}
			if b, err := os.ReadFile(path); err != nil || bytes.Equal(b, before) != (stage == journal) {
				t.Fatal("unexpected database contents", err)
			}
			if _, err := s.Read(t.Context()); err == nil {
				t.Fatal("read interrupted transaction")
			}
		})
	}
}

func TestTimelineReplacement(t *testing.T) {
	for _, name := range []string{"directory", "database", "hardlink", "journal"} {
		t.Run(name, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			other := Store{Dir: fixture(t)}
			now := time.Now()
			for _, st := range []Store{s, other} {
				if got := st.Append(t.Context(), frame(now)); got != "recorded" {
					t.Fatal(got)
				}
			}
			dir := s.Dir.Path + "/timeline"
			p := dir + "/events.db"
			victim := other.Dir.Path + "/timeline/events.db"
			before, err := os.ReadFile(victim)
			if err != nil {
				t.Fatal(err)
			}
			called := false
			s.beforeCommit = func() {
				called = true
				switch name {
				case "directory":
					if err := os.Rename(dir, dir+"-old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(filepath.Dir(victim), dir); err != nil {
						t.Fatal(err)
					}
					victim = p
				case "database", "hardlink":
					if err := os.Rename(p, dir+"-original"); err != nil {
						t.Fatal(err)
					}
					if name == "hardlink" {
						if err := os.Link(victim, p); err != nil {
							t.Fatal(err)
						}
					} else {
						if err := os.Rename(victim, p); err != nil {
							t.Fatal(err)
						}
						victim = p
					}
				case "journal":
					if err := os.Link(victim, p+"-journal"); err != nil {
						t.Fatal(err)
					}
				}
			}
			if got := s.Append(t.Context(), frame(now.Add(time.Second))); got == "recorded" || !called {
				t.Fatal(got)
			}
			if after, err := os.ReadFile(victim); err != nil || !bytes.Equal(before, after) {
				t.Fatal("neighbor changed", err)
			}
		})
	}
}

func TestTimelineSeparateMount(t *testing.T) {
	s := Store{Dir: fixture(t)}
	dir, err := s.Dir.Subdir("timeline")
	if err != nil {
		t.Fatal(err)
	}
	mount, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	checked := false
	s.space = func(f *os.File) bool {
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(info, mount) {
			checked = true
			return false
		}
		return true
	}
	if got := s.Append(t.Context(), frame(time.Now())); got != "low_disk" || !checked {
		t.Fatal(got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("created database on low mount")
	}
}

// Every row is independently valid. Only the total count exceeds policy.
func TestTimelineRefusesExcessRows(t *testing.T) {
	s := Store{Dir: fixture(t)}
	at := time.Now().UTC().Add(-time.Hour)
	if got := s.Append(t.Context(), frame(at)); got != "recorded" {
		t.Fatal(got)
	}
	path := s.Dir.Path + "/timeline/events.db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(t.Context(), "INSERT INTO events VALUES(?,?)")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	for i := 1; i <= maxRows; i++ {
		next := frame(at.Add(time.Duration(i) * time.Millisecond))
		data, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = stmt.ExecContext(t.Context(), next.At.UnixMicro(), data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil || len(before) > maxPayload {
		t.Fatal("invalid count fixture", err)
	}
	if got := s.Append(t.Context(), frame(time.Now())); got == "recorded" {
		t.Fatal("pruned excess rows")
	}
	if _, err := s.Read(t.Context()); err == nil {
		t.Fatal("read excess rows")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("modified over-limit state")
	}
}

func TestTimelineAppendDeadline(t *testing.T) {
	for _, stage := range []string{"cancel", "expire"} {
		t.Run(stage, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s.space = func(*os.File) bool {
					if stage == "cancel" {
						cancel()
					} else {
						time.Sleep(1600 * time.Millisecond)
					}
					return true
				}
				if got := s.Append(ctx, frame(time.Now())); got != "timeout" {
					t.Errorf("capacity returned too late, got %q", got)
				}
				if entries, err := os.ReadDir(s.Dir.Path); err != nil || len(entries) != 0 {
					t.Fatalf("late lock or directory creation: %v %v", entries, err)
				}
			})
		})
	}
}

func TestTimelineCancelBeforeCommit(t *testing.T) {
	s := Store{Dir: fixture(t)}
	now := time.Now()
	if got := s.Append(t.Context(), frame(now)); got != "recorded" {
		t.Fatal(got)
	}
	dir := s.Dir.Path + "/timeline"
	before, err := os.ReadFile(dir + "/events.db")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.beforeCommit = cancel
	s.space = func(*os.File) bool {
		if ctx.Err() != nil {
			t.Error("started another capacity check after cancellation")
		}
		return true
	}
	if got := s.Append(ctx, frame(now.Add(25*time.Hour))); got != "timeout" {
		t.Fatal(got)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("unexpected journal", entries, err)
	}
	if after, err := os.ReadFile(dir + "/events.db"); err != nil || !bytes.Equal(before, after) {
		t.Fatal("cancelled append changed expired row", err)
	}
}

func TestTimelineRepeatedIncident(t *testing.T) {
	s := Store{Dir: fixture(t)}
	at := time.Now().UTC()
	id := digest("repeated")
	cross := func(at time.Time) Frame {
		f := frame(at)
		f.Volumes = []Volume{{1, digest(1), 100}}
		f.Alerts = []Crossing{{id, 1, at.Add(-time.Minute), 3 << 30}}
		return f
	}
	a, b := cross(at), cross(at.Add(time.Hour))
	if got := s.Append(t.Context(), a); got != "recorded" {
		t.Fatal(got)
	}
	if got := s.Append(t.Context(), b); got == "recorded" {
		t.Fatal("reused incident ID")
	}
	for _, filter := range []string{"", id} {
		if _, err := Query([]Frame{a, b}, filter); err == nil {
			t.Fatal("ambiguous query", filter)
		}
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	alterFixture(t, s.Dir.Path+"/timeline/events.db", "INSERT INTO events VALUES(?,?)", b.At.UnixMicro(), raw)
	checkDamagedDatabase(t, s, b.At)
}

func TestTimelineSyncedImages(t *testing.T) {
	for _, stage := range []string{"create", journal, database} {
		for _, damage := range []string{"truncate", "overwrite", "extend"} {
			t.Run(stage+"/"+damage, func(t *testing.T) {
				s := Store{Dir: fixture(t)}
				at := time.Now()
				path := s.Dir.Path + "/timeline/" + database
				var before []byte
				if stage != "create" {
					if got := s.Append(t.Context(), frame(at)); got != "recorded" {
						t.Fatal(got)
					}
					var err error
					before, err = os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				damaged := false
				s.syncFile = func(f *os.File) error {
					if err := f.Sync(); err != nil {
						return err
					}
					if stage != "create" && filepath.Base(f.Name()) != stage {
						return nil
					}
					info, err := f.Stat()
					if err != nil {
						t.Fatal(err)
					}
					switch damage {
					case "truncate":
						err = f.Truncate(0)
					case "overwrite":
						_, err = f.WriteAt([]byte("X"), 0)
					case "extend":
						err = f.Truncate(info.Size() + 1)
					}
					if err != nil {
						t.Fatal(err)
					}
					damaged = true
					return nil
				}
				if got := s.Append(t.Context(), frame(at.Add(25*time.Hour))); !damaged || got != "write_failed" {
					t.Errorf("damaged=%t, append=%s", damaged, got)
				}
				if _, err := s.Read(t.Context()); err == nil {
					t.Error("read interrupted transaction")
				}
				if stage == "create" {
					return
				}
				if _, err := os.Stat(path + "-journal"); err != nil {
					t.Fatal("removed journal", err)
				}
				if stage == database {
					path += "-journal"
				}
				if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, before) {
					t.Fatal("lost original image", err)
				}
			})
		}
	}
}

func TestTimelineJournalDuringDatabaseSync(t *testing.T) {
	s := Store{Dir: fixture(t)}
	at := time.Now()
	if got := s.Append(t.Context(), frame(at)); got != "recorded" {
		t.Fatal(got)
	}
	path := s.Dir.Path + "/timeline/" + journal
	s.syncFile = func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		if filepath.Base(f.Name()) == database {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	if got := s.Append(t.Context(), frame(at.Add(time.Minute))); got != "write_failed" {
		t.Fatal(got)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatal("damaged journal removed or replaced", err)
	}
}

func TestTimelineCommitSpace(t *testing.T) {
	for _, mount := range []string{"state", "timeline"} {
		t.Run(mount, func(t *testing.T) {
			s := Store{Dir: fixture(t)}
			at := time.Now()
			if got := s.Append(t.Context(), frame(at)); got != "recorded" {
				t.Fatal(got)
			}
			low := s.Dir.Path
			if mount == "timeline" {
				low += "/timeline"
			}
			ready := false
			s.beforeCommit = func() { ready = true }
			s.space = func(f *os.File) bool { return !ready || f.Name() != low }
			if got := s.Append(t.Context(), frame(at.Add(25*time.Hour))); got != "low_disk" {
				t.Errorf("append returned %s", got)
			}
			rows, err := s.Read(t.Context())
			if err != nil || len(rows) != 1 || !rows[0].At.Equal(at) {
				t.Fatal("lost prior image", rows, err)
			}
		})
	}
}

func lossEndpoints() (Frame, Frame) {
	at := time.Now().UTC()
	base, cross := frame(at), frame(at.Add(time.Minute))
	id := digest("volume")
	base.Volumes = []Volume{{1, id, 4 << 30}}
	cross.Volumes = []Volume{{1, id, 1 << 30}}
	cross.Alerts = []Crossing{{id, 1, at, 3 << 30}}
	n := int64(4096)
	cross.Scopes = []Scope{{Slot: 1, Kind: "build", ID: id, Device: 1, Bytes: &n}}
	cross.Changes = []Change{{ObservedAt: cross.At, Slot: 1, Device: 1, File: id, After: n, Delta: n, Writer: "unknown"}}
	return base, cross
}

func TestTimelineLossEndpoints(t *testing.T) {
	base, cross := lossEndpoints()
	id := cross.Alerts[0].ID
	for _, available := range []uint64{0, 4<<30 + 1, 1 << 30} {
		base.Volumes[0].Available = available
		for _, filter := range []string{"", id} {
			if _, err := Query([]Frame{base, cross}, filter); err == nil {
				t.Errorf("accepted inconsistent loss at %d, filter %q", available, filter)
			}
		}
	}
	base.Volumes[0].Available = cross.Volumes[0].Available
	s := Store{Dir: fixture(t), rows: 1}
	if got := s.Append(t.Context(), base); got != "recorded" {
		t.Fatal(got)
	}
	if got := s.Append(t.Context(), cross); got == "recorded" {
		t.Fatal("pruned baseline before checking incoming claim")
	}
	raw, err := json.Marshal(cross)
	if err != nil {
		t.Fatal(err)
	}
	alterFixture(t, s.Dir.Path+"/timeline/events.db", "INSERT INTO events VALUES(?,?)", cross.At.UnixMicro(), raw)
	checkDamagedDatabase(t, s, cross.At)
}

func TestTimelineLossUnavailableBaseline(t *testing.T) {
	for _, reason := range []string{"expired", "other boot", "other volume", "other device", "file only"} {
		b, cross := lossEndpoints()
		b.Volumes[0].Available = cross.Volumes[0].Available
		switch reason {
		case "expired":
			b.At = b.At.Add(-time.Minute)
		case "other boot":
			b.Boot = digest("other")
		case "other volume":
			b.Volumes[0].ID = digest("other")
		case "other device":
			b.Volumes[0].Device++
		case "file only":
			b.FilesOnly, b.Volumes = true, nil
		}
		r, err := Query([]Frame{b, cross}, cross.Alerts[0].ID)
		if err != nil || len(r.Incidents) != 1 || !r.Incidents[0].Initial.Partial || len(r.Incidents[0].Evidence) != 0 {
			t.Fatalf("%s: %v %+v", reason, err, r.Incidents)
		}
	}
}

func TestTimelineAllocationBySlot(t *testing.T) {
	_, f := lossEndpoints()
	other := f.Scopes[0]
	other.Slot, other.ID = 3, digest("other scope")
	f.Scopes = append(f.Scopes, other)
	change := f.Changes[0]
	change.File, change.Slot = digest("other file"), 3
	f.Changes = append(f.Changes, change)
	// A disappearance costs nothing against the current allocation.
	change.File = digest("gone")
	change.Before, change.After, change.Delta = 8192, 0, -8192
	f.Changes = append(f.Changes, change)
	if !f.valid() {
		t.Fatal("exact fit on separate slots rejected")
	}
	f.Changes[1].Slot = 1
	if f.valid() {
		t.Fatal("unused allocation on another slot credited")
	}
}
