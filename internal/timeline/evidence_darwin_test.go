package timeline

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"

	"golang.org/x/sys/unix"
)

func TestTimelineChild(t *testing.T) {
	switch os.Getenv("TIMELINE_CHILD") {
	case "parent":
		c := exec.Command(os.Args[0], "-test.run=^TestTimelineChild$")
		c.Stdin, c.Stdout = os.Stdin, os.Stdout
		c.Env = []string{"TIMELINE_CHILD=writer"}
		if err := c.Run(); err != nil {
			t.Fatal(err)
		}
		return
	case "writer":
		// Keep a read-only handle to the other child's output as a negative control.
		if filepath.Base(mustCWD(t)) == "build" {
			read, err := os.Open("../temp/private-name")
			if err != nil {
				t.Fatal(err)
			}
			defer read.Close()
		}
	default:
		return
	}
	f, err := os.OpenFile("private-name", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fmt.Println(os.Getpid())
	in := bufio.NewScanner(os.Stdin)
	if in.Scan() {
		if _, err = f.Write(bytes.Repeat([]byte("SECRET"), 2048)); err != nil {
			t.Fatal(err)
		}
		if err = f.Sync(); err != nil {
			t.Fatal(err)
		}
		fmt.Println("written")
	}
	in.Scan()
}
func mustCWD(t *testing.T) string {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return cwd
}

func writer(t *testing.T, dir string) (Process, Process, func(), func()) {
	t.Helper()
	c := exec.Command(os.Args[0], "-test.run=^TestTimelineChild$")
	c.Env = []string{"TIMELINE_CHILD=parent"}
	c.Dir = dir
	stdin, _ := c.StdinPipe()
	stdout, _ := c.StdoutPipe()
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := false
	closeChild := func() {
		if !done {
			done = true
			stdin.Close()
			if err := c.Wait(); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(closeChild)
	s := bufio.NewScanner(stdout)
	if !s.Scan() {
		t.Fatal(s.Text())
	}
	pid, err := strconv.Atoi(s.Text())
	if err != nil {
		t.Fatal("writer PID")
	}
	root, _, ok := identify(c.Process.Pid)
	if !ok {
		t.Fatal("root unavailable")
	}
	id, _, ok := identify(pid)
	if !ok {
		t.Fatal("fixture identity unavailable")
	}
	return id, root, func() {
		fmt.Fprintln(stdin, "write")
		if !s.Scan() || s.Text() != "written" {
			t.Fatal(s.Text())
		}
	}, closeChild
}
func TestTimelineWrite(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"build", "temp"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	_, _, other, _ := writer(t, dir+"/temp")
	id, root, write, exit := writer(t, dir+"/build")
	task := Task{Trigger: strings.Repeat("1", 32), Task: strings.Repeat("2", 32), Session: strings.Repeat("3", 32), Actor: strings.Repeat("4", 32), Project: strings.Repeat("5", 32), Process: id, Root: &root}
	taskFile := t.TempDir() + "/source"
	declare := func() {
		b, _ := json.Marshal([]Task{task})
		if err := os.WriteFile(taskFile, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	declare()
	tr := Tracker{Source: taskFile, BootID: func() string { return "fixture" }}
	at := time.Now().UTC()
	sample := func() Frame {
		inv, files := hygiene.WatchInventory(t.Context(), dir, 256, nil, &hygiene.Sightings{})
		scope := inv.LossScope(policy.LossTarget{Kind: "build", Path: dir})
		if scope.Bytes == nil {
			t.Fatal(inv.Gaps)
		}
		f := frame(at)
		f.Boot = digest("fixture")
		at = at.Add(time.Second)
		tr.Observe(t.Context(), &f, Pass{Scopes: []monitor.LossScope{scope, scope}, Files: []map[hygiene.FileID]hygiene.FileObservation{files, files}})
		return f
	}
	base := sample()
	write()
	other()
	// Reuse the same baseline and live descriptors for each boot check.
	baseline := tr
	for _, stale := range []string{"", "different"} {
		for _, failAt := range []int{1, 2} {
			tr = baseline
			reads := 0
			tr.BootID = func() string {
				reads++
				if reads == failAt {
					return stale
				}
				return "fixture"
			}
			unverified := sample()
			if reads != failAt || len(unverified.Tasks) != 0 || len(unverified.Changes) != 2 || !slices.Contains(unverified.Gaps, "identity_unverified") {
				t.Fatalf("boot check %d: %d reads, %+v", failAt, reads, unverified)
			}
			for _, c := range unverified.Changes {
				if c.Link != 0 || c.Writer != "unknown" {
					t.Fatal("linked across boot change", c)
				}
			}
		}
	}
	tr = baseline
	at = base.At.Add(time.Second)
	f := sample()
	dev := f.Scopes[0].Device
	base.Volumes = []Volume{{dev, digest(dev), 4 << 30}}
	f.Volumes = []Volume{{dev, digest(dev), 1 << 30}}
	f.Alerts = []Crossing{{digest("fixture"), dev, base.At, 3 << 30}}
	b, _ := json.Marshal(f)
	t.Log(string(b))
	if !f.valid() || bytes.Contains(b, []byte("SECRET")) || bytes.Contains(b, []byte("private-name")) || len(f.Tasks) != 1 || len(f.Changes) != 2 {
		t.Fatal("privacy or coverage")
	}
	if len(f.Tasks[0].Lineage) != 2 || f.Tasks[0].Lineage[1] != root {
		t.Fatal("missing parent")
	}
	var written unix.Stat_t
	if err := unix.Stat(dir+"/build/private-name", &written); err != nil {
		t.Fatal(err)
	}
	links := 0
	for _, ch := range f.Changes {
		if ch.Link == 1 {
			if ch.File != digest(hygiene.FileID{Device: uint64(written.Dev), Inode: written.Ino}) {
				t.Fatal("linked read-only descriptor")
			}
			links++
		}
		if ch.Delta <= 0 {
			t.Fatal("expected allocation")
		}
	}
	if links != 1 {
		t.Fatalf("matched %d", links)
	}
	sd := fixture(t)
	store := Store{Dir: sd}
	if got := store.Append(t.Context(), base); got != "recorded" {
		t.Fatal(got)
	}
	if got := store.Append(t.Context(), f); got != "recorded" {
		t.Fatal(got)
	}
	// A small temporary write is gone by +5m. Only the volume
	// readings and clock are synthetic.
	if err := os.Truncate(dir+"/build/private-name", 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 15; i++ {
		at = f.At.Add(time.Duration(i) * time.Minute)
		follow := sample()
		follow.Volumes = []Volume{{dev, digest(dev), (1 << 30) + uint64(i)*1024}}
		if got := store.Append(t.Context(), follow); got != "recorded" {
			t.Fatal(got)
		}
	}
	rows, err := store.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r, err := Query(rows, f.Alerts[0].ID)
	if err != nil || len(r.Incidents[0].Evidence) != 2 {
		t.Fatal("incident join", err)
	}
	inc := r.Incidents[0]
	if inc.Five.AvailableDelta == nil || *inc.Five.AvailableDelta != 5120 || inc.Fifteen.AvailableDelta == nil || *inc.Fifteen.AvailableDelta != 15360 || len(inc.Fifteen.Scopes) != 1 || inc.Fifteen.Scopes[0].Temporary <= 0 || inc.Fifteen.Scopes[0].Retained <= 0 {
		t.Fatal("incident recovery", inc)
	}
	refs, _ := json.Marshal(inc)
	t.Log(string(refs))
	if bytes.Count(refs, []byte(task.Task)) != 1 {
		t.Fatal("ambiguous link")
	}
	db, _ := os.ReadFile(sd.Path + "/timeline/events.db")
	for _, s := range []string{dir, "SECRET", "private-name", "TIMELINE_CHILD"} {
		if bytes.Contains(db, []byte(s)) {
			t.Fatal("db privacy")
		}
	}
	conflict, _ := json.Marshal([]Task{task, task})
	if err := os.WriteFile(taskFile, conflict, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/build/private-name", bytes.Repeat([]byte("x"), 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if c := sample(); !c.valid() || len(c.Changes) != 1 || c.Changes[0].Link != 0 || !slices.Contains(c.Gaps, "ambiguous") {
		t.Fatal("conflicting declarations", c)
	}
	task.Root = &id
	declare()
	if chain(task) != nil || len(sample().Tasks) != 0 {
		t.Fatal("worker accepted as its own ancestor")
	}
	task.Root = &root
	root.Start++
	declare()
	if len(sample().Tasks) != 0 {
		t.Fatal("parent PID reuse")
	}
	root.Start--
	task.Start++
	declare()
	if len(sample().Tasks) != 0 {
		t.Fatal("PID reuse")
	}
	task.Start--
	// The descriptor is visible for only the first declaration. The
	// second declaration still competes for the same process.
	second := task
	second.Task = digest("competing")
	conflict, _ = json.Marshal([]Task{task, second})
	if err := os.WriteFile(taskFile, conflict, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/build/private-name", bytes.Repeat([]byte("x"), 128<<10), 0600); err != nil {
		t.Fatal(err)
	}
	reads := 0
	tr.BootID = func() string {
		reads++
		if reads == 2 {
			exit()
		}
		return "fixture"
	}
	if c := sample(); !c.valid() || len(c.Changes) != 1 || c.Changes[0].Link != 0 || !slices.Contains(c.Gaps, "ambiguous") {
		t.Error("linked competing declarations across descriptor close", c)
	}
	exit()
	declare()
	if len(sample().Tasks) != 0 {
		t.Fatal("exited writer")
	}
	if err := os.Truncate(dir+"/build/private-name", 0); err != nil {
		t.Fatal(err)
	}
	after := sample()
	if len(after.Changes) != 1 || after.Changes[0].Link != 0 || after.Changes[0].Delta >= 0 {
		t.Fatal(after)
	}
}

// A nil vnode disappears between the list and descriptor calls.
func fixtureDescriptors(files map[int][]*unix.Stat_t) func(int, int, int, []byte) int {
	order := binary.NativeEndian
	return func(call, pid, fd int, buf []byte) int {
		if call == 2 {
			for i := range files[pid] {
				order.PutUint32(buf[8*i:], uint32(5+i))
				order.PutUint32(buf[8*i+4:], 1)
			}
			return 8 * len(files[pid])
		}
		st := files[pid][fd-5]
		if st == nil {
			return -1
		}
		order.PutUint32(buf, 2)
		order.PutUint32(buf[24:], uint32(st.Dev))
		order.PutUint16(buf[28:], unix.S_IFREG)
		order.PutUint16(buf[30:], st.Nlink)
		order.PutUint64(buf[32:], st.Ino)
		return len(buf)
	}
}

func TestTimelineDarwinDevice(t *testing.T) {
	defer func() { procInfo = kernelProcInfo }()
	for _, dev := range []int32{1<<31 - 1, -1 << 31, -1} {
		st := unix.Stat_t{Dev: dev, Ino: 17, Nlink: 1}
		procInfo = fixtureDescriptors(map[int][]*unix.Stat_t{42: {&st}})
		ids, ok := writable(t.Context(), 42)
		if !ok || len(ids) != 1 || !ids[hygiene.FileID{Device: uint64(st.Dev), Inode: st.Ino}] {
			t.Errorf("device %d: %v", dev, ids)
		}
	}
}

func TestTimelineCompetingWriters(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, parent, write, _ := writer(t, dir)
	second, otherParent, _, _ := writer(t, dir)
	key := digest("shared")
	a := Task{Trigger: key, Task: digest("first"), Session: key, Actor: key, Project: key, Process: first, Root: &parent}
	b := a
	b.Task, b.Process, b.Root = digest("second"), second, &otherParent
	tr := Tracker{Source: t.TempDir() + "/tasks", BootID: func() string { return "fixture" }}
	data, err := json.Marshal([]Task{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr.Source, data, 0600); err != nil {
		t.Fatal(err)
	}
	sample := func(available uint64) Frame {
		f := frame(time.Now())
		f.Boot = digest("fixture")
		inv, files := hygiene.WatchInventory(t.Context(), dir, 32, nil, &hygiene.Sightings{})
		scope := inv.LossScope(policy.LossTarget{Kind: "build", Path: dir})
		if scope.Bytes == nil {
			t.Fatal(inv.Gaps)
		}
		f.Volumes = []Volume{{scope.Device, key, available}}
		tr.Observe(t.Context(), &f, Pass{Scopes: []monitor.LossScope{scope}, Files: []map[hygiene.FileID]hygiene.FileObservation{files}})
		return f
	}
	base := sample(4 << 30)
	write()
	baseline := tr
	var st unix.Stat_t
	if err := unix.Stat(dir+"/private-name", &st); err != nil {
		t.Fatal(err)
	}
	for name, pid := range map[string]int{"first": first.PID, "second": second.PID} {
		for reason, descriptors := range map[string][]*unix.Stat_t{
			"missing_vnode": {&st, nil},
			"full_buffer":   make([]*unix.Stat_t, 128),
		} {
			t.Run(reason+"_"+name, func(t *testing.T) {
				defer func() { procInfo = kernelProcInfo }()
				tr = baseline
				files := map[int][]*unix.Stat_t{first.PID: {&st}, second.PID: {&st}}
				files[pid] = descriptors
				procInfo = fixtureDescriptors(files)
				f := sample(1 << 30)
				if !f.valid() || !slices.Contains(f.Gaps, "descriptor_gap") || len(f.Changes) != 1 || f.Changes[0].Link != 0 || f.Changes[0].Writer != "unknown" {
					t.Fatal("expected an unlinked change after a descriptor gap", f)
				}
				if len(f.Tasks) != 2 || !slices.Equal(f.Tasks[0].Lineage, []Process{first, parent}) ||
					!slices.Equal(f.Tasks[1].Lineage, []Process{second, otherParent}) {
					t.Fatal("lost verified task identities", f.Tasks)
				}
			})
		}
		t.Run("link_count_"+name, func(t *testing.T) {
			defer func() { procInfo = kernelProcInfo }()
			multi, other := st, st
			multi.Nlink, other.Ino = 2, st.Ino+1
			files := map[int][]*unix.Stat_t{first.PID: {&st, &other}, second.PID: {&st}}
			files[pid][0] = &multi
			procInfo = fixtureDescriptors(files)
			f := frame(time.Now())
			f.Boot = digest("fixture")
			links := tr.links(t.Context(), &f)
			if !slices.Contains(f.Gaps, "ambiguous") || links[hygiene.FileID{Device: uint64(st.Dev), Inode: st.Ino}] != 0 ||
				links[hygiene.FileID{Device: uint64(other.Dev), Inode: other.Ino}] != 1 {
				t.Fatal("link count changed between scans", links, f.Gaps)
			}
		})
	}
	t.Run("boot_change_after_descriptor_gap", func(t *testing.T) {
		defer func() { procInfo = kernelProcInfo }()
		tr = baseline
		procInfo = fixtureDescriptors(map[int][]*unix.Stat_t{first.PID: {nil}, second.PID: {&st}})
		reads := 0
		tr.BootID = func() string {
			reads++
			if reads == 2 {
				return "changed"
			}
			return "fixture"
		}
		f := sample(1 << 30)
		if !slices.Contains(f.Gaps, "descriptor_gap") || !slices.Contains(f.Gaps, "identity_unverified") ||
			len(f.Tasks) != 1 || f.Tasks[0].Process != second {
			t.Fatal("expected only the verified second task", f)
		}
	})
	tr = baseline
	cross := sample(1 << 30)
	cross.Alerts = []Crossing{{key, cross.Volumes[0].Device, base.At, 3 << 30}}
	check := func(f Frame) {
		t.Helper()
		if first.PID == second.PID || len(f.Tasks) != 2 || f.Tasks[0].Process != first || f.Tasks[1].Process != second ||
			!slices.Contains(f.Gaps, "ambiguous") || len(f.Changes) != 1 {
			t.Fatal("missing competing writers", f)
		}
		if c := f.Changes[0]; c.Delta <= 0 || c.Link != 0 || c.Writer != "unknown" {
			t.Fatal("attributed shared file", c)
		}
	}
	check(cross)
	s := Store{Dir: fixture(t)}
	for _, f := range []Frame{base, cross} {
		if got := s.Append(t.Context(), f); got != "recorded" {
			t.Fatal(got)
		}
	}
	rows, err := s.Read(t.Context())
	if err != nil || len(rows) != 2 {
		t.Fatal("readback", err)
	}
	check(rows[1])
	r, err := Query(rows, key)
	if err != nil || len(r.Frames) != 2 || len(r.Incidents) != 1 {
		t.Fatal("query", err)
	}
	check(r.Frames[1])
	refs := r.Incidents[0].Evidence
	if len(refs) != 1 || refs[0].File != cross.Changes[0].File || refs[0].Task != "" || refs[0].ProcessToFile != "unknown" {
		t.Fatal("incident attributed shared file", refs)
	}
	// Earlier builds could retain a link to the first task when the
	// second task's descriptor or identity check failed.
	rows[1].Tasks = rows[1].Tasks[:1]
	rows[1].Changes[0].Link, rows[1].Changes[0].Writer = 1, "writable_descriptor"
	for _, gap := range []string{"descriptor_gap", "identity_unverified"} {
		rows[1].Gaps = []string{gap}
		if got := s.Append(t.Context(), rows[1]); got != "invalid" {
			t.Fatal("accepted new link across coverage gap", gap, got)
		}
		r, err := Query(rows, key)
		if err != nil || r.Frames[1].Changes[0].Link != 0 || r.Frames[1].Changes[0].Writer != "unknown" ||
			r.Incidents[0].Evidence[0].Task != "" || rows[1].Changes[0].Link != 1 {
			t.Fatal("unsafe link or modified input", gap, err)
		}
	}
}

// Read the five allowlisted fields in a disposable child. Its parent
// is this test, so no real workload supplies process evidence.
func TestTimelineDeclaration(t *testing.T) {
	if os.Getenv("TEST_DECLARATION") == "1" {
		task, ok := ParentTask()
		if !ok {
			t.Fatal("parent not found")
		}
		if err := json.NewEncoder(os.Stdout).Encode(task); err != nil {
			t.Fatal(err)
		}
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTimelineDeclaration$")
	cmd.Env = []string{"TEST_DECLARATION=1", "SECRET=PRIVATE_SECRET"}
	for _, key := range []string{"TASK", "TRIGGER", "PROJECT", "ACTOR", "SESSION"} {
		cmd.Env = append(cmd.Env, "AGENT_REAPER_"+key+"_ID="+strings.Repeat("a", 32))
	}
	out, err := cmd.Output()
	var task Task
	if err != nil || json.NewDecoder(bytes.NewReader(out)).Decode(&task) != nil || task.PID != os.Getpid() || !task.valid() || bytes.Contains(out, []byte("PRIVATE_SECRET")) {
		t.Fatal("parent capture failed", err)
	}
}

func TestTimelineMovedWriter(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir + "/child", dir + "/sibling"} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := dir + "/child/private-name"
	if err := os.WriteFile(source, bytes.Repeat([]byte("a"), 4096), 0600); err != nil {
		t.Fatal(err)
	}
	id, root, write, _ := writer(t, dir+"/child")
	key := digest("moving")
	task := Task{Trigger: key, Task: key, Session: key, Actor: key, Project: key, Process: id, Root: &root}
	data, _ := json.Marshal([]Task{task})
	tr := Tracker{Source: t.TempDir() + "/tasks", BootID: func() string { return "fixture" }}
	if err := os.WriteFile(tr.Source, data, 0600); err != nil {
		t.Fatal(err)
	}
	sample := func() Frame {
		f := frame(time.Now())
		f.Boot = digest("fixture")
		var p Pass
		for _, path := range []string{dir + "/child", dir} {
			inv, files := hygiene.WatchInventory(t.Context(), path, 256, nil, &hygiene.Sightings{})
			p.Scopes = append(p.Scopes, inv.LossScope(policy.LossTarget{Kind: "build", Path: path}))
			p.Files = append(p.Files, files)
		}
		p.Finished = time.Now().UTC()
		tr.Observe(t.Context(), &f, p)
		return f
	}
	sample()
	if err := os.Rename(source, dir+"/sibling/moved"); err != nil {
		t.Fatal(err)
	}
	write()
	f := sample()
	if !f.valid() || len(f.Changes) != 1 {
		t.Fatal(f)
	}
	c := f.Changes[0]
	if c.Slot != 2 || c.Before == 0 || c.Delta <= 0 || c.Link != 1 || c.Writer != "writable_descriptor" {
		t.Fatal(c)
	}
}

func TestTimelineLateOpener(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	walk := func() Pass {
		inv, files := hygiene.WatchInventory(t.Context(), dir, 256, nil, &hygiene.Sightings{})
		scope := inv.LossScope(policy.LossTarget{Kind: "temp", Path: dir})
		if scope.Bytes == nil {
			t.Fatal(inv.Gaps)
		}
		return Pass{Scopes: []monitor.LossScope{scope}, Files: []map[hygiene.FileID]hygiene.FileObservation{files}}
	}
	tr := Tracker{BootID: func() string { return "fixture" }}
	base := frame(time.Now())
	base.Boot = digest("fixture")
	tr.Observe(t.Context(), &base, walk())
	f := frame(time.Now())
	f.Boot = base.Boot
	if err := os.WriteFile(dir+"/private-name", bytes.Repeat([]byte("x"), 8192), 0600); err != nil {
		t.Fatal(err)
	}
	p := walk()
	// The competing process opens the same inode read-write after the
	// metadata walk. Both identity checks and the descriptor read succeed.
	id, root, _, _ := writer(t, dir)
	key := digest("late")
	task := Task{Trigger: key, Task: key, Session: key, Actor: key, Project: key, Process: id, Root: &root}
	data, _ := json.Marshal([]Task{task})
	tr.Source = t.TempDir() + "/tasks"
	if err := os.WriteFile(tr.Source, data, 0600); err != nil {
		t.Fatal(err)
	}
	tr.Observe(t.Context(), &f, p)
	if !f.valid() || len(f.Tasks) != 1 || len(f.Changes) != 1 || !slices.Contains(f.Gaps, "timing_unverified") {
		t.Fatal(f)
	}
	ch := f.Changes[0]
	if ch.Link != 0 || ch.Writer != "unknown" || ch.ObservedAt.UnixMicro() >= id.Start || f.Tasks[0].DescriptorAt.UnixMicro() < id.Start {
		t.Fatal("late link", f)
	}
	f.Changes[0].Link = 1
	f.Changes[0].Writer = "writable_descriptor"
	if f.valid() {
		t.Fatal("accepted backdated link")
	}
}
