package history

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

var day0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

// stateDir returns a disposable private state directory with neighbouring
// F02 state (ledger, anchor, lock, plans) and an outside sentinel.
func stateDir(t *testing.T) (state, outside string) {
	t.Helper()
	root := t.TempDir()
	state = filepath.Join(root, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"audit.jsonl", "audit.head", "lock"} {
		writeFile(t, filepath.Join(state, n), "keep\n")
	}
	if err := os.Mkdir(filepath.Join(state, "plans"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(state, "plans", "p.json"), "{}\n")
	outside = filepath.Join(root, "outside.txt")
	writeFile(t, outside, "outside\n")
	return state, outside
}

func writeFile(t *testing.T, p, data string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, state string) *Store {
	t.Helper()
	s, err := OpenForWrite(state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func mustUntouched(t *testing.T, state, outside string) {
	t.Helper()
	for _, p := range []string{"audit.jsonl", "audit.head", "lock", "plans/p.json"} {
		b, err := os.ReadFile(filepath.Join(state, p))
		if err != nil || (p != "plans/p.json" && string(b) != "keep\n") {
			t.Errorf("neighbour %s changed or missing: %q %v", p, b, err)
		}
	}
	if b, err := os.ReadFile(outside); err != nil || string(b) != "outside\n" {
		t.Errorf("outside sentinel changed or missing: %q %v", b, err)
	}
}

func TestOpenReadOnlyNeverCreates(t *testing.T) {
	state, _ := stateDir(t)
	if _, err := Open(state); !errors.Is(err, ErrAbsent) {
		t.Fatalf("Open on fresh state = %v, want ErrAbsent", err)
	}
	if _, err := os.Lstat(filepath.Join(state, DirName)); !os.IsNotExist(err) {
		t.Fatal("read-only Open created the history directory")
	}
}

func TestAppendAndRead(t *testing.T) {
	state, outside := stateDir(t)
	s := mustWrite(t, state)
	for i := 0; i < 3; i++ {
		if err := s.Append(SeriesSample, day0.Add(time.Duration(i)*time.Minute), []byte(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Append(SeriesGrowth, day0, []byte(`{"g":1}`)); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, DirName)
	if got := names(t, dir); strings.Join(got, ",") != "g-20261120-0001.jsonl,s-20261120-0001.jsonl" {
		t.Fatalf("segments = %v", got)
	}
	fi, _ := os.Lstat(dir)
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("history dir mode = %v", fi.Mode().Perm())
	}
	fi, _ = os.Lstat(filepath.Join(dir, "s-20261120-0001.jsonl"))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("segment mode = %v", fi.Mode().Perm())
	}
	r, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := r.Read(SeriesSample, day0)
	if err != nil || len(got.Lines) != 3 || string(got.Lines[2]) != `{"n":2}` || got.Damaged != 0 || got.InProgress {
		t.Fatalf("read = %+v %v", got, err)
	}
	mustUntouched(t, state, outside)
	for _, bad := range [][]byte{nil, []byte("a\nb"), make([]byte, MaxLine)} {
		if err := s.Append(SeriesSample, day0, bad); err == nil {
			t.Errorf("accepted invalid record of %d bytes", len(bad))
		}
	}
}

func TestRolloverByDaySizeAndCrashTail(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	dir := filepath.Join(state, DirName)
	if err := s.Append(SeriesSample, day0, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	// Day change.
	if err := s.Append(SeriesSample, day0.Add(24*time.Hour), []byte(`{"a":2}`)); err != nil {
		t.Fatal(err)
	}
	// Crash tail: an unterminated line in the newest segment starts a new one.
	f, _ := os.OpenFile(filepath.Join(dir, "s-20261121-0001.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"partial`)
	f.Close()
	if err := s.Append(SeriesSample, day0.Add(24*time.Hour+time.Minute), []byte(`{"a":3}`)); err != nil {
		t.Fatal(err)
	}
	// Size: a segment past 4 MiB rolls over.
	big := filepath.Join(dir, "s-20261121-0002.jsonl")
	f, _ = os.OpenFile(big, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(strings.Repeat("x", maxSegment) + "\n")
	f.Close()
	if err := s.Append(SeriesSample, day0.Add(24*time.Hour+2*time.Minute), []byte(`{"a":4}`)); err != nil {
		t.Fatal(err)
	}
	want := "s-20261120-0001.jsonl,s-20261121-0001.jsonl,s-20261121-0002.jsonl,s-20261121-0003.jsonl"
	if got := strings.Join(names(t, dir), ","); got != want {
		t.Fatalf("segments = %s, want %s", got, want)
	}
	r, _ := Open(state)
	defer r.Close()
	got, _ := r.Read(SeriesSample, day0)
	// {"partial in a non-newest segment is a rolled-over crash remnant (pass 22);
	// the over-long line is damage.
	if got.Damaged != 1 || got.CrashTails != 1 || got.InProgress || len(got.Lines) != 4 {
		t.Fatalf("read = damaged %d in-progress %v lines %d", got.Damaged, got.InProgress, len(got.Lines))
	}
}

func TestInProgressTail(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	s.Append(SeriesSample, day0, []byte(`{"a":1}`))
	f, _ := os.OpenFile(filepath.Join(state, DirName, "s-20261120-0001.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"in-flight`)
	f.Close()
	r, _ := Open(state)
	defer r.Close()
	got, _ := r.Read(SeriesSample, day0)
	if !got.InProgress || got.Damaged != 0 || len(got.Lines) != 1 {
		t.Fatalf("read = %+v", got)
	}
}

func TestBackwardsClockAppendsToLatestDay(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	s.Append(SeriesSample, day0.Add(24*time.Hour), []byte(`{"a":1}`))
	if err := s.Append(SeriesSample, day0, []byte(`{"a":0}`)); err != nil {
		t.Fatal(err)
	}
	if got := names(t, filepath.Join(state, DirName)); len(got) != 1 || got[0] != "s-20261121-0001.jsonl" {
		t.Fatalf("segments = %v", got)
	}
}

func TestOpenChecksRefuse(t *testing.T) {
	// Symlinked history directory.
	state, outside := stateDir(t)
	target := t.TempDir()
	os.Chmod(target, 0o700)
	if err := os.Symlink(target, filepath.Join(state, DirName)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenForWrite(state); err == nil || !strings.Contains(err.Error(), "symbolic") {
		t.Fatalf("symlinked samples/: err = %v", err)
	}
	if got := names(t, target); len(got) != 0 {
		t.Fatalf("wrote through symlinked dir: %v", got)
	}
	// Wrong mode on the directory.
	state2, _ := stateDir(t)
	os.Mkdir(filepath.Join(state2, DirName), 0o755)
	os.Chmod(filepath.Join(state2, DirName), 0o755)
	if _, err := OpenForWrite(state2); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Fatalf("0755 samples/: err = %v", err)
	}
	mustUntouched(t, state, outside)
}

func TestSegmentChecksRefuseAndNothingOutsideIsReached(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir, outside string)
		want  string
	}{
		{"symlink", func(t *testing.T, dir, outside string) {
			os.Symlink(outside, filepath.Join(dir, "s-20261120-0001.jsonl"))
		}, "symbolic"},
		{"hard link", func(t *testing.T, dir, outside string) {
			if err := os.Link(outside, filepath.Join(dir, "s-20261120-0001.jsonl")); err != nil {
				t.Fatal(err)
			}
		}, "hard links"},
		{"mode", func(t *testing.T, dir, _ string) {
			p := filepath.Join(dir, "s-20261120-0001.jsonl")
			os.WriteFile(p, []byte("x\n"), 0o644)
			os.Chmod(p, 0o644)
		}, "mode"},
		{"directory", func(t *testing.T, dir, _ string) {
			os.Mkdir(filepath.Join(dir, "s-20261120-0001.jsonl"), 0o700)
		}, "not a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, outside := stateDir(t)
			s := mustWrite(t, state)
			dir := filepath.Join(state, DirName)
			tc.setup(t, dir, outside)
			err := s.Append(SeriesSample, day0, []byte(`{"a":1}`))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("append = %v, want refusal containing %q", err, tc.want)
			}
			mustUntouched(t, state, outside)
			// Prune refuses to delete it too.
			res, err := s.Prune(day0.Add(100*24*time.Hour), 48*time.Hour, 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Deleted) != 0 {
				t.Fatalf("pruned a refused entry: %+v", res)
			}
			mustUntouched(t, state, outside)
			if _, err := os.Lstat(filepath.Join(dir, "s-20261120-0001.jsonl")); err != nil {
				t.Fatalf("refused entry removed: %v", err)
			}
		})
	}
}

func seed(t *testing.T, dir, name string, size int) {
	t.Helper()
	writeFile(t, filepath.Join(dir, name), strings.Repeat("y", size-1)+"\n")
}

func TestPruneRetentionAndCap(t *testing.T) {
	state, outside := stateDir(t)
	s := mustWrite(t, state)
	dir := filepath.Join(state, DirName)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, n := range []string{
		"s-20261101-0001.jsonl", // expired (retention 14d)
		"s-20261114-0001.jsonl", // day ended 14d12h ago: expired
		"s-20261120-0001.jsonl", // kept by retention
		"s-20261121-0001.jsonl",
		"s-20261128-0001.jsonl", // day ended 12h ago: young guard
		"s-20261129-0001.jsonl", // newest
		"g-20261101-0001.jsonl", // growth: expired by retention
		"g-20261120-0001.jsonl", // growth: never pruned by cap
	} {
		seed(t, dir, n, 1000)
	}
	writeFile(t, filepath.Join(dir, "notes.txt"), "keep\n")
	writeFile(t, filepath.Join(dir, "s-2026-bad.jsonl"), "keep\n")
	os.Symlink(outside, filepath.Join(dir, "s-20261102-0001.jsonl")) // matching name, symlink: never deleted
	res, err := s.Prune(now, 14*24*time.Hour, 2500)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(res.Deleted)
	// Retention removes 1101, 1114, g-1101; the cap (2500 bytes over 4000 of
	// sample segments left) removes 1120 and 1121, then stops at the guards.
	want := "g-20261101-0001.jsonl,s-20261101-0001.jsonl,s-20261114-0001.jsonl,s-20261120-0001.jsonl,s-20261121-0001.jsonl"
	if got := strings.Join(res.Deleted, ","); got != want {
		t.Fatalf("deleted = %s, want %s", got, want)
	}
	left := strings.Join(names(t, dir), ",")
	for _, keep := range []string{"s-20261128-0001.jsonl", "s-20261129-0001.jsonl", "g-20261120-0001.jsonl", "notes.txt", "s-2026-bad.jsonl", "s-20261102-0001.jsonl"} {
		if !strings.Contains(left, keep) {
			t.Errorf("%s was deleted; left = %s", keep, left)
		}
	}
	if !contains(res.Refused, "s-20261102-0001.jsonl") {
		t.Errorf("symlinked segment not reported as refused: %+v", res)
	}
	if res.CapUnmet {
		t.Errorf("cap reported unmet: 2000 bytes of sample segments left under 2500")
	}
	mustUntouched(t, state, outside)
	// A cap below the guarded segments is reported, not forced.
	res, _ = s.Prune(now, 14*24*time.Hour, 10)
	if !res.CapUnmet || len(res.Deleted) != 0 {
		t.Fatalf("unmeetable cap: %+v", res)
	}
}

func TestPruneBoundedPerCall(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	dir := filepath.Join(state, DirName)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 80; i++ {
		seed(t, dir, segName(SeriesSample, start.Add(time.Duration(i)*24*time.Hour), 1), 10)
	}
	res, _ := s.Prune(start.Add(400*24*time.Hour), 48*time.Hour, 1<<30)
	if len(res.Deleted) != maxPruneCalls {
		t.Fatalf("deleted %d, want %d per call", len(res.Deleted), maxPruneCalls)
	}
}

// Review pass 5: an oversized segment is damaged, never read by its length.
func TestOversizedSegmentNotRead(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	s.Append(SeriesSample, day0, []byte(`{"a":1}`))
	p := filepath.Join(state, DirName, "s-20261120-0001.jsonl")
	f, _ := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	f.Truncate(maxSegment + MaxLine + 4096) // sparse; the test owns this file
	f.Close()
	r, _ := Open(state)
	defer r.Close()
	got, _ := r.Read(SeriesSample, day0)
	if got.Damaged != 1 || len(got.Lines) != 0 {
		t.Fatalf("oversized read = damaged %d lines %d", got.Damaged, len(got.Lines))
	}
}

// Review pass 9: a failing segment outside the read window is still refused.
func TestReadChecksSkippedSegments(t *testing.T) {
	state, outside := stateDir(t)
	s := mustWrite(t, state)
	s.Append(SeriesSample, day0.Add(10*24*time.Hour), []byte(`{"a":1}`))
	os.Symlink(outside, filepath.Join(state, DirName, "s-20261101-0001.jsonl"))
	r, _ := Open(state)
	defer r.Close()
	got, _ := r.Read(SeriesSample, day0.Add(10*24*time.Hour))
	if len(got.Refused) != 1 || got.Refused[0] != "s-20261101-0001.jsonl" || len(got.Lines) != 1 {
		t.Fatalf("read = %+v", got)
	}
}

// Review pass 12: an unlink failure is reported, not silently ignored.
func TestPruneReportsFailures(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	dir := filepath.Join(state, DirName)
	seed(t, dir, "s-20200101-0001.jsonl", 10)
	seed(t, dir, "s-20261129-0001.jsonl", 10)
	os.Chmod(dir, 0o500) // the test owns this directory; unlink now fails with EACCES
	defer os.Chmod(dir, 0o700)
	res, err := s.Prune(time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC), 14*24*time.Hour, 1<<30)
	if err == nil || !strings.Contains(err.Error(), "s-20200101-0001.jsonl") || len(res.Deleted) != 0 {
		t.Fatalf("prune with failing unlink: res=%+v err=%v", res, err)
	}
}

// Pass 22 (P1): a crash remnant left in a rolled-over segment is not damage;
// pass 23: a blank line is damage.
func TestRolledCrashTailAndBlankLines(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	dir := filepath.Join(state, DirName)
	s.Append(SeriesSample, day0, []byte(`{"a":1}`))
	f, _ := os.OpenFile(filepath.Join(dir, "s-20261120-0001.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString(`{"partial`)
	f.Close()
	if err := s.Append(SeriesSample, day0.Add(time.Minute), []byte(`{"a":2}`)); err != nil { // rolls over
		t.Fatal(err)
	}
	r, _ := Open(state)
	defer r.Close()
	got, _ := r.Read(SeriesSample, day0)
	if got.Damaged != 0 || got.CrashTails != 1 || len(got.Lines) != 2 {
		t.Fatalf("rolled crash tail: damaged %d crash tails %d lines %d", got.Damaged, got.CrashTails, len(got.Lines))
	}
	f, _ = os.OpenFile(filepath.Join(dir, "s-20261120-0002.jsonl"), os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString("\n")
	f.Close()
	got, _ = r.Read(SeriesSample, day0)
	if got.Damaged != 1 {
		t.Fatalf("blank line: damaged %d", got.Damaged)
	}
}

// A batch is written with one write and one flush per segment, not one per
// line, rolling over at the segment size like single appends.
func TestAppendBatchFlushesOncePerSegment(t *testing.T) {
	state, _ := stateDir(t)
	s := mustWrite(t, state)
	var syncs int
	orig := fsyncFD
	fsyncFD = func(fd int) error { syncs++; return orig(fd) }
	t.Cleanup(func() { fsyncFD = orig })
	lines := make([][]byte, 3000)
	for i := range lines {
		lines[i] = []byte(fmt.Sprintf(`{"g":%d}`, i))
	}
	n, err := s.AppendBatch(SeriesGrowth, day0, lines)
	if err != nil || n != len(lines) {
		t.Fatalf("AppendBatch = %d, %v", n, err)
	}
	if syncs > 2 { // the new segment's file and its directory
		t.Fatalf("%d flushes for one batch", syncs)
	}
	// A batch larger than a segment rolls over; every line is readable in order.
	big := make([][]byte, 50)
	for i := range big {
		big[i] = []byte(fmt.Sprintf(`{"b":%d,"pad":"%s"}`, i, strings.Repeat("x", 100<<10)))
	}
	if n, err := s.AppendBatch(SeriesGrowth, day0, big); err != nil || n != len(big) {
		t.Fatalf("big AppendBatch = %d, %v", n, err)
	}
	if got := names(t, filepath.Join(state, DirName)); strings.Join(got, ",") != "g-20261120-0001.jsonl,g-20261120-0002.jsonl" {
		t.Fatalf("segments = %v", got)
	}
	r, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := r.Read(SeriesGrowth, day0)
	if err != nil || len(got.Lines) != len(lines)+len(big) || got.Damaged != 0 || !strings.HasPrefix(string(got.Lines[len(got.Lines)-1]), `{"b":49,`) {
		t.Fatalf("read %d lines, damaged %d, %v", len(got.Lines), got.Damaged, err)
	}
	if _, err := s.AppendBatch(SeriesGrowth, day0, [][]byte{[]byte("ok"), []byte("two\nlines")}); err == nil {
		t.Fatal("a batch with an invalid line was accepted")
	}
}
