package timeline

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

func TestTimelinePresenceOnly(t *testing.T) {
	for _, name := range []string{"hardlink", ".git"} {
		t.Run(name, func(t *testing.T) {
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			a, b := dir+"/a", dir+"/b"
			for _, root := range []string{a, b} {
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
			}
			var tr Tracker
			sample := func() Frame {
				f := frame(time.Now())
				var p Pass
				for _, root := range []string{a, b} {
					inv, files := hygiene.WatchInventory(t.Context(), root, 32, nil, &hygiene.Sightings{})
					scope, protected := inv.TimelineScope(policy.LossTarget{Kind: "build", Path: root})
					p.Scopes = append(p.Scopes, scope)
					p.Protected = append(p.Protected, protected)
					p.Files = append(p.Files, files)
				}
				p.Finished = time.Now().UTC()
				tr.Observe(t.Context(), &f, p)
				if !f.valid() {
					t.Fatal(f)
				}
				return f
			}
			src, dst := a+"/file", b+"/"+name
			if err := os.WriteFile(src, bytes.Repeat([]byte("x"), 8192), 0600); err != nil {
				t.Fatal(err)
			}
			if f := sample(); f.Scopes[0].Bytes == nil || *f.Scopes[0].Bytes == 0 {
				t.Fatal("missing baseline", f)
			}
			if err := os.Rename(src, dst); err != nil {
				t.Fatal(err)
			}
			if name == "hardlink" {
				if err := os.Link(dst, dir+"/alias"); err != nil {
					t.Fatal(err)
				}
			}
			f := sample()
			if len(f.Changes) != 0 || f.Scopes[1].Gap == "" {
				t.Error("false disappearance or lost gap", f)
			}
			if name == "hardlink" {
				if err := os.Remove(dir + "/alias"); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(dst, src); err != nil {
				t.Fatal(err)
			}
			if f := sample(); len(f.Changes) != 0 {
				t.Error("false creation", f.Changes)
			}
			if err := os.Truncate(src, 0); err != nil {
				t.Fatal(err)
			}
			if f := sample(); len(f.Changes) != 1 || f.Changes[0].Delta >= 0 {
				t.Error("lost next measured change", f.Changes)
			}
		})
	}
}

func TestTimelineIncident(t *testing.T) {
	at := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	id := strings.Repeat("c", 32)
	var rows []Frame
	for i := 0; i <= 16; i++ {
		f := frame(at.Add(time.Duration(i) * time.Minute))
		f.Volumes = []Volume{{1, digest(1), uint64(100 + i)}}
		n := int64(100)
		if i == 0 {
			f.Volumes[0].Available += 2<<30 + 2
		}
		if i == 1 {
			f.Alerts = []Crossing{{id, 1, at, 2<<30 + 1}}
			n = 200
		}
		if i == 2 {
			n = 350
		}
		if i >= 3 {
			n = 150
		}
		f.Scopes = []Scope{{Slot: 1, Kind: "temp", ID: digest(1), Device: 1, Bytes: &n}}
		rows = append(rows, f)
	}
	r, err := Query(rows, id)
	if err != nil || len(r.Incidents) != 1 {
		t.Fatal(err)
	}
	inc := r.Incidents[0]
	if inc.Five.AvailableDelta == nil || *inc.Five.AvailableDelta != 5 || inc.Fifteen.AvailableDelta == nil || *inc.Fifteen.AvailableDelta != 15 {
		t.Fatal(inc)
	}
	v := inc.Fifteen.Scopes[0]
	if v.Peak != 350 || v.Temporary != 200 || v.Retained != 50 {
		t.Fatalf("%+v", v)
	}
	rows[4].Scopes[0] = Scope{Slot: 1, Kind: "temp", Gap: "timeout"}
	rows[10].Boot = digest(123)
	r, _ = Query(rows, id)
	if r.Incidents[0].Fifteen.AvailableDelta != nil || !r.Incidents[0].Five.Partial {
		t.Fatal("concealed discontinuity")
	}
	if _, err := Query(rows, strings.Repeat("b", 32)); err == nil {
		t.Fatal("unknown incident")
	}
}

func TestTimelineDeclarations(t *testing.T) {
	file := t.TempDir() + "/tasks"
	id := strings.Repeat("e", 32)
	data, _ := json.Marshal([]Task{{Trigger: id, Task: id, Actor: id, Project: id, Session: id, Process: Process{42, 45}}})
	for _, b := range [][]byte{data, bytes.Replace(data, []byte("{"), []byte(`{"pid":99,`), 1), bytes.Replace(data, []byte(id), []byte("PRIVATE_SECRET"), 1), append(data, '1'), bytes.Repeat([]byte("x"), 4097)} {
		if err := os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, ok := declarations(file); ok != bytes.Equal(data, b) {
			t.Fatal("unexpected declaration validation")
		}
	}
}

func TestTimelineDeclarationAliases(t *testing.T) {
	file := t.TempDir() + "/tasks"
	id := digest(1)
	task := Task{Trigger: id, Task: id, Actor: id, Project: id, Session: id, Process: Process{42, 45}, Root: &Process{20, 30}}
	data, _ := json.Marshal([]Task{task})
	for _, alias := range []string{"ſtart_us", `\u017ftart_us`, "Start_us", `\u0073tart_us`} {
		for _, value := range []string{"45", "30"} {
			key := `"start_us":` + value
			b := strings.Replace(string(data), key, key+`,"`+alias+`":1`, 1)
			if err := os.WriteFile(file, []byte(b), 0600); err != nil {
				t.Fatal(err)
			}
			if _, ok := declarations(file); ok {
				t.Fatalf("accepted %s at %s", alias, value)
			}
		}
	}
}

func TestTimelineDeclarationPrivacy(t *testing.T) {
	id := digest("private")
	data, err := json.Marshal([]Task{{Trigger: id, Task: id, Actor: id, Project: id, Session: id, Process: Process{42, 45}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []string{"owner", "mode", "hard link", "replacement"} {
		t.Run(change, func(t *testing.T) {
			path := t.TempDir() + "/tasks"
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			if _, ok := declarations(path); !ok {
				t.Fatal("private declaration refused")
			}
			checked := false
			tasks, ok := readDeclarations(path, func(path string) (os.FileInfo, error) {
				checked = true
				var err error
				switch change {
				case "mode":
					err = os.Chmod(path, 0644)
				case "hard link":
					err = os.Link(path, path+".link")
				case "replacement":
					if err = os.Rename(path, path+".old"); err == nil {
						err = os.WriteFile(path, data, 0600)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
				if change == "owner" {
					// Simulate a foreign owner only on the final lookup.
					info.Sys().(*syscall.Stat_t).Uid++
				}
				return info, nil
			})
			if !checked || ok || len(tasks) != 0 {
				t.Fatal("accepted changed task file or skipped final check")
			}
		})
	}
}

func TestTimelineCoverageChange(t *testing.T) {
	var tr Tracker
	n := int64(1)
	complete := monitor.LossScope{Kind: "build", Device: 1, Stamp: "root", Bytes: &n}
	pass := func(second monitor.LossScope) bool {
		f := frame(time.Now())
		p := Pass{Scopes: []monitor.LossScope{{Kind: "temp", Gap: "incomplete"}, second}, Files: make([]map[hygiene.FileID]hygiene.FileObservation, 2)}
		return tr.Observe(t.Context(), &f, p)
	}
	pass(complete)
	pass(complete)
	if pass(complete) {
		t.Fatal("repeated coverage")
	}
	if !pass(monitor.LossScope{Kind: "build", Gap: "timeout"}) || !pass(monitor.LossScope{Kind: "build", Gap: "budget_exhausted"}) || !pass(complete) {
		t.Fatal("lost per-slot coverage")
	}
	complete.Stamp = "new"
	if !pass(complete) {
		t.Fatal("lost identity change")
	}
}

func TestTimelineMovedFile(t *testing.T) {
	at := time.Now().UTC()
	id := hygiene.FileID{Device: 1, Inode: 42}
	for _, tc := range []struct {
		roots          [2]string
		from, to, want string
	}{
		{[2]string{"child", "parent"}, "child", "sibling", "parent"},
		{[2]string{"child", "parent"}, "sibling", "child", "parent"},
		{[2]string{"child", "sibling"}, "child", "sibling", "sibling"},
	} {
		observe := func(tr *Tracker, when time.Time, location string, n int64) Frame {
			f := frame(when)
			p := Pass{Finished: when.Add(time.Millisecond)}
			for _, root := range tc.roots {
				var size int64
				files := map[hygiene.FileID]hygiene.FileObservation{}
				if root == "parent" || root == location {
					files[id] = hygiene.FileObservation{Bytes: n, At: when}
					size = n
				}
				p.Files = append(p.Files, files)
				p.Scopes = append(p.Scopes, monitor.LossScope{Kind: "build", Device: 1, Stamp: root, Bytes: &size})
			}
			tr.Observe(t.Context(), &f, p)
			return f
		}
		for range 2 {
			for _, after := range []int64{4096, 8192, 2048, 0} {
				var tr Tracker
				observe(&tr, at, tc.from, 4096)
				f := observe(&tr, at.Add(time.Second), tc.to, after)
				if after == 4096 {
					if len(f.Changes) != 0 {
						t.Fatalf("%+v move alone: %+v", tc, f.Changes)
					}
					continue
				}
				if !f.valid() || len(f.Changes) != 1 {
					t.Fatalf("%+v after=%d: %+v", tc, after, f.Changes)
				}
				c := f.Changes[0]
				if c.Before != 4096 || c.After != after || c.ObservedAt != f.At || tc.roots[c.Slot-1] != tc.want {
					t.Fatalf("%+v after=%d: %+v", tc, after, c)
				}
			}
			tc.roots[0], tc.roots[1] = tc.roots[1], tc.roots[0]
		}
	}
}

func TestTimelineIncidentCaps(t *testing.T) {
	var tr Tracker
	now := time.Now()
	observe := func(i int, n int64) Frame {
		f := frame(now.Add(time.Duration(i) * time.Minute))
		f.Volumes = []Volume{{1, digest(1), 100}}
		files := map[hygiene.FileID]hygiene.FileObservation{}
		for j := range 65 {
			files[hygiene.FileID{Device: 1, Inode: uint64(j + 1)}] = hygiene.FileObservation{Bytes: n, At: f.At}
		}
		total := n * int64(len(files))
		p := Pass{Scopes: []monitor.LossScope{{Kind: "temp", Device: 1, Stamp: "x", Bytes: &total}}, Files: []map[hygiene.FileID]hygiene.FileObservation{files}}
		tr.Observe(t.Context(), &f, p)
		if !f.valid() {
			t.Fatal("invalid capped frame")
		}
		return f
	}
	base, first := observe(0, 0), observe(1, 1)
	a := Crossing{digest(2), 1, base.At, 3 << 30}
	inc := Incident{Crossing: a}
	inc.link([]Frame{base, first}, first)
	if len(inc.Evidence) != 64 || !inc.Capped {
		t.Fatal("frame truncation lost")
	}
	second, broken, cross := observe(2, 2), observe(3, 2), observe(4, 2)
	broken.Volumes[0].ID = digest(9)
	inc = Incident{Crossing: a}
	inc.link([]Frame{base, first, second, broken, cross}, cross)
	if len(inc.Evidence) != 0 {
		t.Fatal("ignored volume break after cap")
	}
}

func TestTimelineHostGapBeforeCrossing(t *testing.T) {
	at := time.Now().UTC()
	id := digest(1)
	var rows []Frame
	for i := 0; i <= 18; i++ {
		f := frame(at.Add(time.Duration(i) * time.Minute))
		n := int64(i * 4096)
		f.Scopes = []Scope{{Slot: 1, Kind: "temp", ID: id, Device: 1, Bytes: &n}}
		if i == 1 || i == 2 {
			f.FilesOnly = true
		} else {
			f.Volumes = []Volume{{1, id, uint64(200 - i)}}
		}
		if i == 0 {
			f.Volumes[0].Available = 3<<30 + 197
		}
		if i == 3 {
			f.Alerts = []Crossing{{id, 1, at, 3 << 30}}
			f.Changes = []Change{{ObservedAt: f.At, Slot: 1, Device: 1, File: id, After: n, Delta: n, Writer: "unknown"}}
		}
		rows = append(rows, f)
	}
	for _, gap := range []bool{true, false} {
		if !gap {
			rows[2].FilesOnly = false
			rows[2].Volumes = []Volume{{1, id, 198}}
		}
		r, err := Query(rows, id)
		if err != nil {
			t.Fatal(err)
		}
		inc := r.Incidents[0]
		for _, x := range []Reading{inc.Initial, inc.Five, inc.Fifteen} {
			if x.Partial != gap || x.AvailableDelta == nil || len(x.Scopes) != 1 {
				t.Fatal("incorrect coverage", x)
			}
		}
		if (len(inc.Evidence) == 0) != gap {
			t.Fatal("unexpected references", inc.Evidence)
		}
	}
}

func TestTimelineIncidentLimit(t *testing.T) {
	at := time.Now().UTC()
	base, older, latest := frame(at), frame(at.Add(time.Minute)), frame(at.Add(2*time.Minute))
	for i := range 16 {
		latest.Volumes = append(latest.Volumes, Volume{uint64(i + 1), digest(i), 100})
		latest.Alerts = append(latest.Alerts, Crossing{digest(i), uint64(i + 1), at, 3 << 30})
	}
	for _, extra := range []bool{false, true} {
		if extra {
			older.Volumes = []Volume{{1, digest(0), 100}}
			older.Alerts = []Crossing{{digest(16), 1, at, 3 << 30}}
		}
		r, err := Query([]Frame{base, older, latest}, "")
		if err != nil || len(r.Incidents) != 16 || r.Truncated != extra {
			t.Fatal(err, len(r.Incidents), r.Truncated)
		}
	}
}

func TestTimelineFrameLimit(t *testing.T) {
	at := time.Now().UTC()
	var rows []Frame
	for i := range 101 {
		rows = append(rows, frame(at.Add(time.Duration(i)*time.Second)))
	}
	for _, n := range []int{100, 101} {
		r, err := Query(rows[:n], "")
		if err != nil || len(r.Frames) != 100 || r.Truncated != (n > 100) || !r.Frames[0].At.Equal(rows[n-100].At) {
			t.Fatal(err, len(r.Frames), r.Truncated)
		}
	}
}

func TestTimelineAliasEndpoint(t *testing.T) {
	at := time.Now().UTC()
	base, cross := frame(at), frame(at.Add(time.Minute))
	id := digest(1)
	base.Volumes = []Volume{{1, id, 4 << 30}}
	cross.Volumes = []Volume{{1, id, 1 << 30}}
	cross.Alerts = []Crossing{{id, 1, at, 3 << 30}}
	before, after := int64(4096), int64(8192)
	for slot := 1; slot <= 3; slot++ {
		base.Scopes = append(base.Scopes, Scope{Slot: slot, Kind: "build", ID: id, Device: 1, Bytes: &before})
		cross.Scopes = append(cross.Scopes, Scope{Slot: slot, Kind: "build", ID: id, Device: 1, Bytes: &after})
	}
	cross.Scopes[0] = Scope{Slot: 1, Kind: "build", Gap: "timeout"}
	cross.Gaps = []string{"partial"}
	r, err := Query([]Frame{base, cross}, id)
	if err != nil {
		t.Fatal(err)
	}
	got := r.Incidents[0].Initial
	if !got.Partial || len(got.Scopes) != 1 || got.Scopes[0].Slot != 2 || got.Scopes[0].Retained != after-before {
		t.Fatal("lost or repeated alias", got)
	}
}

// A negative size denotes a measured directory without the file.
func observeSlots(t *testing.T, tr *Tracker, at time.Time, sizes [2]int64, last, failed int) Frame {
	t.Helper()
	id := hygiene.FileID{Device: 1, Inode: 42}
	f := frame(at)
	p := Pass{Finished: at.Add(time.Second)}
	for i, n := range sizes {
		files := map[hygiene.FileID]hygiene.FileObservation{}
		var total int64
		if n >= 0 {
			when := at
			if i == last {
				when = when.Add(time.Millisecond)
			}
			files[id] = hygiene.FileObservation{Bytes: n, At: when}
			total = n
		}
		s := monitor.LossScope{Kind: "build", Device: 1, Stamp: digest(i), Bytes: &total}
		if i == failed {
			s = monitor.LossScope{Kind: "build", Gap: "incomplete"}
		}
		p.Files = append(p.Files, files)
		p.Scopes = append(p.Scopes, s)
	}
	tr.Observe(t.Context(), &f, p)
	if !f.valid() {
		t.Fatal(f)
	}
	return f
}

func TestTimelineMoveAcrossGap(t *testing.T) {
	at := time.Now().UTC()
	for _, tc := range []struct {
		name                    string
		old, now                [2]int64
		failedBefore, failedNow int
	}{
		{"recovering destination", [2]int64{4096, -1}, [2]int64{-1, 8192}, 1, -1},
		{"source unavailable", [2]int64{-1, 4096}, [2]int64{8192, -1}, -1, 1},
		{"partial destination", [2]int64{4096, -1}, [2]int64{-1, 8192}, -1, 1},
		{"partial source", [2]int64{-1, 4096}, [2]int64{8192, -1}, 1, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tr Tracker
			observeSlots(t, &tr, at, tc.old, 1, tc.failedBefore)
			f := observeSlots(t, &tr, at.Add(time.Minute), tc.now, 1, tc.failedNow)
			if len(f.Changes) != 0 {
				t.Fatal("claimed a change across a gap", f.Changes)
			}
			next := tc.now
			for i, n := range next {
				if n > 0 {
					next[i] += 4096
				}
			}
			f = observeSlots(t, &tr, at.Add(2*time.Minute), next, 1, -1)
			if tc.now[1] > 0 && tc.failedNow == 1 {
				if len(f.Changes) != 0 {
					t.Fatal("incomplete walk used as baseline", f.Changes)
				}
			} else if len(f.Changes) != 1 || f.Changes[0].Delta != 4096 {
				t.Fatal("lost growth after recovery", f.Changes)
			}
		})
	}
}

func TestTimelineOverlapBaseline(t *testing.T) {
	at := time.Now().UTC()
	for _, late := range []int{0, 1} {
		for _, failed := range []int{-1, late} {
			var tr Tracker
			before := [2]int64{4096, 4096}
			during := before
			during[late] = 8192
			observeSlots(t, &tr, at, before, late, -1)
			first := observeSlots(t, &tr, at.Add(time.Minute), during, late, -1)
			if len(first.Changes) != 1 || first.Changes[0].Delta != 4096 || first.Changes[0].Slot != late+1 {
				t.Fatal("lost latest growth", first.Changes)
			}
			after := [2]int64{8192, 8192}
			if failed >= 0 {
				after[failed] = -1
			}
			second := observeSlots(t, &tr, at.Add(2*time.Minute), after, 1-late, failed)
			if len(second.Changes) != 0 {
				t.Errorf("late slot %d, failed %d: repeated growth %v", late, failed, second.Changes)
			}
		}
	}
}

func TestTimelineConflictingTies(t *testing.T) {
	at := time.Now().UTC()
	for _, tie := range [][2]int64{{4096, 8192}, {8192, 4096}} {
		for _, next := range [][2]int64{{8192, 8192}, {-1, -1}} {
			var tr Tracker
			observeSlots(t, &tr, at, [2]int64{2048, 2048}, -1, -1)
			f := observeSlots(t, &tr, at.Add(time.Minute), tie, -1, -1)
			if len(f.Changes) != 0 || !slices.Contains(f.Gaps, "partial") {
				t.Errorf("conflict %v: changes %v gaps %v", tie, f.Changes, f.Gaps)
			}
			f = observeSlots(t, &tr, at.Add(2*time.Minute), next, -1, -1)
			if len(f.Changes) != 0 {
				t.Errorf("used %v as baseline for %v: %v", tie, next, f.Changes)
			}
			f = observeSlots(t, &tr, at.Add(3*time.Minute), [2]int64{12288, 12288}, -1, -1)
			if len(f.Changes) != 1 || f.Changes[0].Delta != 12288-max(0, next[0]) {
				t.Errorf("lost fresh baseline after %v: %v", next, f.Changes)
			}
		}
	}
}

func TestTimelineTieResolution(t *testing.T) {
	at := time.Now().UTC()
	unresolved := hygiene.FileID{Device: 1, Inode: 42}
	resolved := hygiene.FileID{Device: 1, Inode: 43}
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}} {
		var tr Tracker
		sample := func(minute int) Frame {
			f := frame(at.Add(time.Duration(minute) * time.Minute))
			p := Pass{Finished: f.At.Add(time.Second)}
			for _, i := range order {
				n := int64(4096 * (i + 1))
				if minute > 0 {
					n = 16384
				}
				files := map[hygiene.FileID]hygiene.FileObservation{}
				total := n
				if i == 2 {
					files[resolved] = hygiene.FileObservation{Bytes: n, At: f.At.Add(time.Millisecond)}
				} else {
					files[resolved] = hygiene.FileObservation{Bytes: n, At: f.At}
					files[unresolved] = files[resolved]
					total += n
				}
				p.Scopes = append(p.Scopes, monitor.LossScope{Kind: "build", Device: 1, Stamp: digest(i), Bytes: &total})
				p.Files = append(p.Files, files)
			}
			tr.Observe(t.Context(), &f, p)
			return f
		}
		base, next := sample(0), sample(1)
		if !slices.Contains(base.Gaps, "partial") || !next.valid() || len(next.Changes) != 1 ||
			next.Changes[0].File != digest(resolved) || next.Changes[0].Delta != 4096 {
			t.Fatalf("order %v: gaps %v, changes %v", order, base.Gaps, next.Changes)
		}
	}
}

func TestTimelineBindAliases(t *testing.T) {
	at := time.Now().UTC()
	id := digest("alert")
	for _, remount := range []bool{false, true} {
		var tr Tracker
		s := Store{Dir: fixture(t)}
		for i := range 2 {
			f := frame(at.Add(time.Duration(i) * time.Minute))
			f.Volumes = []Volume{{1, digest("volume"), 4 << 30}}
			if i == 1 {
				f.Volumes[0].Available = 1 << 30
				f.Alerts = []Crossing{{id, 1, at, 3 << 30}}
			}
			var p Pass
			for slot, root := range []string{"same", "same", "other"} {
				n := int64(4096 * (1 + i))
				stamp := digest(slot)
				if i == 1 && slot == 0 && remount {
					stamp = digest("remounted")
				}
				p.Scopes = append(p.Scopes, monitor.LossScope{Kind: "build", Device: 1, Stamp: stamp, Root: root, Bytes: &n})
				p.Files = append(p.Files, nil)
			}
			tr.Observe(t.Context(), &f, p)
			if got := s.Append(t.Context(), f); got != "recorded" {
				t.Fatal(got)
			}
		}
		rows, err := s.Read(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if remount {
			want = 2
		}
		for _, legacyStart := range []bool{false, true} {
			if legacyStart {
				for i := range rows[0].Scopes {
					rows[0].Scopes[i].Root = ""
				}
			}
			r, err := Query(rows, id)
			if err != nil {
				t.Fatal(err)
			}
			got := r.Incidents[0].Initial
			if got.Partial != remount || len(got.Scopes) != 2 || got.Scopes[0].Slot != want || got.Scopes[0].Retained != 4096 || got.Scopes[1].Slot != 3 {
				t.Errorf("remount=%t legacy start=%t: %+v", remount, legacyStart, got)
			}
		}
	}
}

func TestTimelineNewOverlap(t *testing.T) {
	at := time.Now().UTC()
	for _, n := range []int64{4096, 8192} {
		var tr Tracker
		observeSlots(t, &tr, at, [2]int64{4096, -1}, 1, -1)
		f := observeSlots(t, &tr, at.Add(time.Minute), [2]int64{n, 8192}, 1, -1)
		want := 1
		if n == 4096 {
			want = 2
		}
		if len(f.Changes) != 1 || f.Changes[0].Slot != want || f.Changes[0].Delta != 4096 {
			t.Fatal("wrong destination for growth", f.Changes)
		}
	}
}

func TestTimelineScopeGaps(t *testing.T) {
	for _, tc := range []struct {
		name   string
		minute int
		gap    string
	}{
		{"baseline", 0, "protected_excluded"},
		{"crossing", 1, "protected_excluded"},
		{"intermediate", 3, "protected_excluded"},
		{"failed sibling", 8, "timeout"},
		{"complete", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, cross := lossEndpoints()
			var rows []Frame
			for i := range 17 {
				f := frame(base.At.Add(time.Duration(i) * time.Minute))
				f.Volumes = cross.Volumes
				if i == 0 {
					f.Volumes = base.Volumes
				}
				if i == 1 {
					f.Alerts = cross.Alerts
				}
				f.Scopes = []Scope{cross.Scopes[0]}
				if i == tc.minute {
					if tc.gap == "timeout" {
						f.Scopes = append(f.Scopes, Scope{Slot: 2, Kind: "build", Gap: tc.gap})
					} else {
						f.Scopes[0].Gap = tc.gap
					}
					if i > 1 {
						f.FilesOnly, f.Volumes = true, nil
					}
				}
				rows = append(rows, f)
			}
			r, err := Query(rows, cross.Alerts[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			inc := r.Incidents[0]
			for minute, got := range map[int]Reading{1: inc.Initial, 6: inc.Five, 16: inc.Fifteen} {
				if got.Partial != (tc.gap != "" && minute >= tc.minute) || got.AvailableDelta == nil || len(got.Scopes) != 1 {
					t.Errorf("minute %d: %+v", minute, got)
				}
			}
		})
	}
}

func TestTimelineScopePairing(t *testing.T) {
	base, cross := lossEndpoints()
	first := cross.Scopes[0]
	alias := first
	alias.Slot = 2
	other := alias
	other.ID = digest("other")
	one := []Scope{first}
	two := []Scope{first, other}
	aliases := []Scope{first, alias}
	for _, tc := range []struct {
		name                  string
		before, during, after []Scope
		partial               bool
	}{
		{"new slot", one, one, two, true},
		{"new alias", one, one, aliases, true},
		{"removed slot", two, two, one, true},
		{"transient slot", one, two, one, true},
		{"missing alias", aliases, one, aliases, true},
		{"remounted alias", aliases, two, aliases, true},
		{"stable aliases", aliases, aliases, aliases, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mid := frame(base.At.Add(time.Second))
			mid.FilesOnly = true
			base.Scopes, mid.Scopes, cross.Scopes = tc.before, tc.during, tc.after
			r, err := Query([]Frame{base, mid, cross}, cross.Alerts[0].ID)
			if err != nil {
				t.Fatal(err)
			}
			got := r.Incidents[0].Initial
			if got.Partial != tc.partial || got.AvailableDelta == nil || len(got.Scopes) != 1 || got.Scopes[0].Slot != 1 {
				t.Fatal(got)
			}
		})
	}
}

func TestTimelineVolumeLimit(t *testing.T) {
	at := time.Now().UTC()
	s := monitor.Sample{Time: at, Boot: "fixture"}
	var alerts []monitor.LossReport
	for dev := uint64(1); dev <= 65; dev++ {
		v := monitor.Filesystem{Key: digest(dev), Device: dev, Total: monitor.Num(8 << 30), Free: monitor.Num(1 << 30), Available: monitor.Num(1 << 30)}
		s.Filesystems = append(s.Filesystems, v)
		alerts = append(alerts, monitor.LossReport{ID: digest(dev), Device: dev, Start: at.Add(-time.Minute), Lost: 3 << 30})
	}
	exact := s
	exact.Filesystems = exact.Filesystems[:64]
	if f := NewFrame(exact, alerts[:64]); !f.valid() || len(f.Volumes) != 64 || len(f.Alerts) != 64 || len(f.Gaps) != 0 {
		t.Fatal("lost exact fit", f.Gaps)
	}
	for _, tc := range []struct {
		name   string
		alerts []monitor.LossReport
		last   uint64
	}{
		{"quiet", nil, 64},
		{"late crossing", alerts[64:], 65},
		{"all crossing", alerts, 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := NewFrame(s, tc.alerts)
			if !f.valid() || len(f.Volumes) != 64 || len(f.Alerts) != min(64, len(tc.alerts)) ||
				!slices.Contains(f.Gaps, "volumes_capped") || slices.Contains(f.Gaps, "alerts_capped") != (len(tc.alerts) > 64) {
				t.Fatalf("volumes=%d alerts=%d gaps=%v", len(f.Volumes), len(f.Alerts), f.Gaps)
			}
			for i, v := range f.Volumes {
				if i < 63 && v.Device != uint64(i+1) || i == 63 && v.Device != tc.last {
					t.Fatalf("slot %d: device %d", i, v.Device)
				}
			}
			store := Store{Dir: fixture(t)}
			if got := store.Append(t.Context(), f); got != "recorded" {
				t.Fatal(got)
			}
			rows, err := store.Read(t.Context())
			if err != nil || len(rows) != 1 || !slices.Equal(rows[0].Gaps, f.Gaps) {
				t.Fatal("readback", err)
			}
			if len(tc.alerts) > 0 {
				report, err := Query(rows, digest(tc.last))
				if err != nil || len(report.Incidents) != 1 || report.Incidents[0].Device != tc.last || !report.Incidents[0].Initial.Partial {
					t.Fatal("missing incident or invented baseline", err)
				}
			}
		})
	}
}
