package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
)

var t0 = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

const digestA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func newLedger(t *testing.T) (*Ledger, *state.Dir) {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(d, false)
	if err != nil {
		t.Fatal(err)
	}
	l := New(sd)
	now := t0
	l.Now = func() time.Time { now = now.Add(time.Second); return now }
	l.User = User{UID: 501, Name: "tester"}
	return l, sd
}

func mustRead(t *testing.T, l *Ledger) *Log {
	t.Helper()
	lg, err := l.Read()
	if err != nil {
		t.Fatal(err)
	}
	return lg
}

func created(id string) Record {
	exp := t0.Add(15 * time.Minute)
	return Record{Type: TypePlanCreated, Plan: id, Digest: digestA, Kind: KindCleanup, Expires: &exp}
}

func TestAppendChainsAndFlushes(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	if len(lg.Records) != 0 || len(lg.Problems) != 0 {
		t.Fatalf("empty ledger: %+v", lg)
	}
	for _, r := range []Record{created("p1"), {Type: TypeApplyStarted, Plan: "p1"}} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(l.Path)
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("lines = %d", len(lines))
	}
	again := mustRead(t, l)
	if len(again.Problems) != 0 {
		t.Fatalf("problems: %v", again.Problems)
	}
	r1, r2 := again.Records[0], again.Records[1]
	sum := sha256.Sum256(lines[0])
	if r1.Seq != 1 || r2.Seq != 2 || r1.Prev != "" || r2.Prev != hex.EncodeToString(sum[:]) {
		t.Fatalf("chain: %+v %+v", r1, r2)
	}
	if r1.User.UID != 501 || r1.User.Name != "tester" || r1.Time.IsZero() || r1.V != 1 {
		t.Fatalf("header: %+v", r1)
	}
	if fi, _ := os.Lstat(l.Path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("ledger mode %v", fi.Mode())
	}
}

func TestAppendFlushFailureIsError(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	l.Sync = func(*os.File) error { return errors.New("injected flush failure") }
	if err := l.Append(lg, created("p1")); err == nil {
		t.Fatal("flush failure must be returned")
	}
	if len(lg.Records) != 0 {
		t.Fatal("record must not be counted as stored when its flush failed")
	}
}

func TestAppendNeverRewrites(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	_ = l.Append(lg, created("p1"))
	before, _ := os.ReadFile(l.Path)
	_ = l.Append(lg, Record{Type: TypePlanRefused, Plan: "p1", Reason: "wrong digest"})
	after, _ := os.ReadFile(l.Path)
	if !bytes.HasPrefix(after, before) {
		t.Fatal("append changed existing bytes")
	}
}

func TestAppendRejectsInvalidRecords(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	bad := []Record{
		{Type: "teleport", Plan: "p1"},
		{Type: TypeOutcome, Plan: "p1", Outcome: "vaporised", Member: &Member{PID: 5}},
		{Type: TypeOutcome, Plan: "p1", Outcome: OutcomeDone},
		{Type: TypePlanCreated, Plan: "p1", Digest: "short", Kind: KindCleanup},
		{Type: TypeApplyStarted},
	}
	for _, r := range bad {
		if err := l.Append(lg, r); err == nil {
			t.Errorf("invalid record accepted: %+v", r)
		}
	}
	if _, err := os.Lstat(l.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid records must not be written")
	}
}

func writeRaw(t *testing.T, l *Ledger, content string) {
	t.Helper()
	if err := os.WriteFile(l.Path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func goodLedger(t *testing.T) (*Ledger, []string) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	for _, r := range []Record{created("p1"), {Type: TypeApplyStarted, Plan: "p1"}, {Type: TypeApplyEnded, Plan: "p1", Counts: map[string]int{}}} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := os.ReadFile(l.Path)
	return l, strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
}

func TestVerifyDetectsDamage(t *testing.T) {
	cases := map[string]func(lines []string) string{
		"malformed": func(ls []string) string { return ls[0] + "\n{not json\n" + ls[2] + "\n" },
		"unknown field": func(ls []string) string {
			return strings.Replace(ls[0], `"v":1`, `"v":1,"extra":true`, 1) + "\n" + ls[1] + "\n" + ls[2] + "\n"
		},
		"deleted middle": func(ls []string) string { return ls[0] + "\n" + ls[2] + "\n" },
		"duplicated":     func(ls []string) string { return ls[0] + "\n" + ls[1] + "\n" + ls[1] + "\n" + ls[2] + "\n" },
		"reordered":      func(ls []string) string { return ls[1] + "\n" + ls[0] + "\n" + ls[2] + "\n" },
		"edited": func(ls []string) string {
			return strings.Replace(ls[0], "p1", "p2", 1) + "\n" + ls[1] + "\n" + ls[2] + "\n"
		},
		"truncated": func(ls []string) string { return ls[0] + "\n" + ls[1] + "\n" + ls[2][:len(ls[2])/2] },
	}
	for name, mutate := range cases {
		l, lines := goodLedger(t)
		writeRaw(t, l, mutate(lines))
		lg, err := l.Read()
		if err != nil {
			t.Fatalf("%s: read: %v", name, err)
		}
		if len(lg.Problems) == 0 && !lg.PartialTail {
			t.Errorf("%s: damage not detected", name)
		}
		if lg.Intact() {
			t.Errorf("%s: Intact() = true", name)
		}
	}
	l, _ := goodLedger(t)
	if lg := mustRead(t, l); !lg.Intact() || len(lg.Problems) != 0 {
		t.Fatalf("good ledger reported problems: %v", lg.Problems)
	}
}

func TestReadRefusesSymlinkedLedger(t *testing.T) {
	l, _ := newLedger(t)
	target := filepath.Join(t.TempDir(), "elsewhere.jsonl")
	_ = os.WriteFile(target, nil, 0o600)
	if err := os.Symlink(target, l.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Read(); err == nil {
		t.Fatal("symlinked ledger must be refused")
	}
	if err := l.Append(&Log{}, created("p1")); err == nil {
		t.Fatal("append through a symlink must be refused")
	}
}

func TestStatusDerivation(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	appendAll := func(rs ...Record) {
		for _, r := range rs {
			if err := l.Append(lg, r); err != nil {
				t.Fatal(err)
			}
		}
	}
	appendAll(created("pending"), created("refused"), Record{Type: TypePlanRefused, Plan: "refused", Reason: "wrong digest"},
		created("applied"), Record{Type: TypeApplyStarted, Plan: "applied"}, Record{Type: TypeApplyEnded, Plan: "applied", Counts: map[string]int{"done": 1}},
		created("dangling"), Record{Type: TypeApplyStarted, Plan: "dangling"},
		created("interrupted"), Record{Type: TypeApplyStarted, Plan: "interrupted"}, Record{Type: TypeInterrupted, Plan: "interrupted", Missing: []int{7}})
	plans := lg.Plans()
	now := t0.Add(time.Minute)
	want := map[string]Status{"pending": StatusPending, "refused": StatusPending, "applied": StatusApplied, "dangling": StatusInterrupted, "interrupted": StatusInterrupted}
	for id, st := range want {
		if got := plans[id].Status(now); got != st {
			t.Errorf("%s: status %s, want %s", id, got, st)
		}
	}
	if got := plans["pending"].Status(t0.Add(16 * time.Minute)); got != StatusExpired {
		t.Errorf("expired plan: %s", got)
	}
	if got := plans["applied"].Status(t0.Add(16 * time.Minute)); got != StatusApplied {
		t.Errorf("an applied plan stays applied after expiry: %s", got)
	}
	if _, ok := plans["never-recorded"]; ok {
		t.Fatal("unrecorded plan must not appear")
	}
	if !plans["dangling"].NeedsReconcile() || plans["interrupted"].NeedsReconcile() || plans["applied"].NeedsReconcile() {
		t.Fatal("NeedsReconcile wrong")
	}
}

func TestReconcileInterrupted(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	m := func(pid int) *Member {
		return &Member{PID: pid, Start: t0, UID: 501, Exe: "x", Comm: "x", Category: "orphans"}
	}
	for _, r := range []Record{
		created("p1"), {Type: TypeApplyStarted, Plan: "p1"},
		{Type: TypeIntent, Plan: "p1", Member: m(10), Signal: "TERM"},
		{Type: TypeOutcome, Plan: "p1", Member: m(10), Outcome: OutcomeDone},
		{Type: TypeIntent, Plan: "p1", Member: m(11), Signal: "TERM"},
	} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	members := func(id string) ([]int, error) { return []int{10, 11, 12}, nil }
	n, err := l.Reconcile(lg, members)
	if err != nil || n != 1 {
		t.Fatalf("reconcile: n=%d err=%v", n, err)
	}
	last := lg.Records[len(lg.Records)-1]
	if last.Type != TypeInterrupted || last.Plan != "p1" || len(last.Missing) != 2 || last.Missing[0] != 11 || last.Missing[1] != 12 {
		t.Fatalf("interrupted record: %+v", last)
	}
	if n, err := l.Reconcile(lg, members); err != nil || n != 0 {
		t.Fatalf("second reconcile must be a no-op: n=%d err=%v", n, err)
	}
	if st := lg.Plans()["p1"].Status(t0); st != StatusInterrupted {
		t.Fatalf("status %s", st)
	}
	// Members of an unreadable plan fall back to intents without outcome.
	l2, _ := newLedger(t)
	lg2 := mustRead(t, l2)
	_ = l2.Append(lg2, created("p2"))
	_ = l2.Append(lg2, Record{Type: TypeApplyStarted, Plan: "p2"})
	_ = l2.Append(lg2, Record{Type: TypeIntent, Plan: "p2", Member: m(20), Signal: "TERM"})
	if _, err := l2.Reconcile(lg2, func(string) ([]int, error) { return nil, errors.New("gone") }); err != nil {
		t.Fatal(err)
	}
	if last := lg2.Records[len(lg2.Records)-1]; len(last.Missing) != 1 || last.Missing[0] != 20 {
		t.Fatalf("fallback missing = %v", last.Missing)
	}
}

func TestOutcomesForPlan(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	m := func(pid int) *Member { return &Member{PID: pid, Start: t0, UID: 501, Category: "orphans"} }
	for _, r := range []Record{
		created("p1"), {Type: TypeApplyStarted, Plan: "p1"},
		{Type: TypeOutcome, Plan: "p1", Member: m(1), Outcome: OutcomeSurvived},
		{Type: TypeOutcome, Plan: "p1", Member: m(2), Outcome: OutcomeRaced, Reason: "new child"},
		{Type: TypeApplyEnded, Plan: "p1", Counts: map[string]int{"survived": 1, "raced": 1}},
	} {
		if err := l.Append(lg, r); err != nil {
			t.Fatal(err)
		}
	}
	got := lg.Plans()["p1"].Outcomes
	if got[1].Outcome != OutcomeSurvived || got[2].Outcome != OutcomeRaced {
		t.Fatalf("outcomes = %+v", got)
	}
}

// Pass-2 finding: any non-whitespace after a record is damage, including a
// stray closing bracket that Decoder.More does not see.
func TestVerifyRejectsTrailingBytes(t *testing.T) {
	for _, tail := range []string{"}", "]", " {}", " x"} {
		// On the last line: no successor's hash chain can catch it.
		l, lines := goodLedger(t)
		writeRaw(t, l, lines[0]+"\n"+lines[1]+"\n"+lines[2]+tail+"\n")
		lg, err := l.Read()
		if err != nil {
			t.Fatal(err)
		}
		if lg.Intact() {
			t.Errorf("tail %q accepted as intact", tail)
		}
		if _, err := parseLine([]byte(lines[0] + tail)); err == nil {
			t.Errorf("parseLine accepted tail %q", tail)
		}
	}
}

// Pass-5 finding: refusal records must name a plan like every other type.
func TestRefusalRequiresPlanID(t *testing.T) {
	l, _ := newLedger(t)
	lg := mustRead(t, l)
	if err := l.Append(lg, Record{Type: TypePlanRefused, Reason: "wrong digest"}); err == nil {
		t.Fatal("refusal without plan id accepted")
	}
}

// Pass-6 finding: removing whole trailing records, deleting the ledger, or
// editing the last record is detected through the anchor.
func TestAnchorDetectsTailTruncation(t *testing.T) {
	headFile := func(l *Ledger) string { return filepath.Join(filepath.Dir(l.Path), HeadName) }
	cases := map[string]func(l *Ledger, lines []string){
		"drop last record": func(l *Ledger, ls []string) { writeRaw(t, l, ls[0]+"\n"+ls[1]+"\n") },
		"drop last two":    func(l *Ledger, ls []string) { writeRaw(t, l, ls[0]+"\n") },
		"delete ledger":    func(l *Ledger, ls []string) { _ = os.Remove(l.Path) },
		"edit last record": func(l *Ledger, ls []string) {
			edited := strings.Replace(ls[2], `"plan":"p1"`, `"plan":"p9"`, 1)
			if edited == ls[2] {
				t.Fatal("edit anchor not found")
			}
			writeRaw(t, l, ls[0]+"\n"+ls[1]+"\n"+edited+"\n")
		},
		"anchor missing": func(l *Ledger, ls []string) { _ = os.Remove(headFile(l)) },
		"anchor rolled back": func(l *Ledger, ls []string) {
			_ = os.WriteFile(headFile(l), []byte(`{"v":1,"seq":1,"hash":"`+lineHash([]byte(ls[0]))+`"}`), 0o600)
		},
	}
	for name, mutate := range cases {
		l, lines := goodLedger(t)
		mutate(l, lines)
		lg, err := l.Read()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if lg.Intact() {
			t.Errorf("%s: not detected", name)
		}
	}
	// Crash window: the ledger may be exactly one record ahead of the anchor.
	l, lines := goodLedger(t)
	_ = os.WriteFile(headFile(l), []byte(`{"v":1,"seq":2,"hash":"`+lineHash([]byte(lines[1]))+`"}`), 0o600)
	if lg, _ := l.Read(); !lg.Intact() {
		t.Fatalf("one-record lag must be tolerated: %v", lg.Problems)
	}
	// First append without an anchor (crash before the anchor write).
	l2, _ := newLedger(t)
	lg2 := mustRead(t, l2)
	_ = l2.Append(lg2, created("p1"))
	_ = os.Remove(headFile(l2))
	if lg, _ := l2.Read(); !lg.Intact() {
		t.Fatalf("single record without anchor must be tolerated: %v", lg.Problems)
	}
	if fi, err := os.Lstat(headFile(l)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("anchor file: %v %v", fi, err)
	}
}

// Pass-7 finding: the anchor must be exactly one head object (no trailing
// bytes, not oversized).
func TestAnchorRejectsTrailingAndOversized(t *testing.T) {
	headFile := func(l *Ledger) string { return filepath.Join(filepath.Dir(l.Path), HeadName) }
	for name, extra := range map[string]string{"junk": " junk", "second value": ` {"v":1}`, "oversized": " " + strings.Repeat(" ", 5000) + "x"} {
		l, _ := goodLedger(t)
		b, err := os.ReadFile(headFile(l))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(headFile(l), append(b, []byte(extra)...), 0o600); err != nil {
			t.Fatal(err)
		}
		if lg, _ := l.Read(); lg.Intact() {
			t.Errorf("%s: anchor with trailing data accepted", name)
		}
	}
	l, _ := goodLedger(t)
	b, _ := os.ReadFile(headFile(l))
	_ = os.WriteFile(headFile(l), append(b, '\n'), 0o600)
	if lg, _ := l.Read(); !lg.Intact() {
		t.Fatalf("trailing whitespace must be accepted: %v", lg.Problems)
	}
}
