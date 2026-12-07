package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
)

func auditLog() *audit.Log {
	t0 := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	exp := t0.Add(time.Hour)
	m := &audit.Member{PID: 7, Comm: "node", Category: "orphans"}
	return &audit.Log{Records: []audit.Record{
		{Seq: 1, Time: t0, User: audit.User{UID: 501, Name: "u"}, Type: audit.TypePlanCreated, Plan: "p1", Digest: strings.Repeat("a", 64), Kind: audit.KindCleanup, Expires: &exp},
		{Seq: 2, Time: t0.Add(time.Minute), User: audit.User{UID: 501}, Type: audit.TypePlanCreated, Plan: "p2", Digest: strings.Repeat("b", 64), Kind: audit.KindCleanup, Expires: &exp},
		{Seq: 3, Time: t0.Add(2 * time.Minute), User: audit.User{UID: 501}, Type: audit.TypeOutcome, Plan: "p1", Member: m, Outcome: audit.OutcomeDone},
		{Seq: 4, Time: t0.Add(3 * time.Minute), User: audit.User{UID: 501}, Type: audit.TypeOutcome, Plan: "p1", Member: m, Outcome: audit.OutcomeSkipped, Reason: "busy"},
	}}
}

func TestAuditFilters(t *testing.T) {
	lg := auditLog()
	seqs := func(f AuditFilter) []int64 {
		var b bytes.Buffer
		if err := WriteAudit(&b, lg, f, nil, false, true); err != nil {
			t.Fatal(err)
		}
		var d AuditDoc
		if err := json.Unmarshal(b.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, r := range d.Records {
			out = append(out, r.Seq)
		}
		return out
	}
	since := time.Date(2026, 11, 29, 10, 1, 30, 0, time.UTC)
	until := time.Date(2026, 11, 29, 10, 2, 30, 0, time.UTC)
	cases := map[string]struct {
		f    AuditFilter
		want []int64
	}{
		"all":     {AuditFilter{}, []int64{1, 2, 3, 4}},
		"plan":    {AuditFilter{Plan: "p2"}, []int64{2}},
		"since":   {AuditFilter{Since: &since}, []int64{3, 4}},
		"until":   {AuditFilter{Until: &until}, []int64{1, 2, 3}},
		"outcome": {AuditFilter{Outcomes: []string{audit.OutcomeSkipped}}, []int64{4}},
	}
	for name, c := range cases {
		if got := seqs(c.f); !equalSeqs(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

func equalSeqs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestAuditProblemsAndInProgress(t *testing.T) {
	var b bytes.Buffer
	_ = WriteAudit(&b, auditLog(), AuditFilter{}, []audit.Problem{{Line: 3, Msg: "hash chain broken"}}, false, false)
	if !strings.Contains(b.String(), "ledger: line 3: hash chain broken") {
		t.Fatalf("text: %s", b.String())
	}
	b.Reset()
	_ = WriteAudit(&b, &audit.Log{}, AuditFilter{}, nil, true, true)
	var d AuditDoc
	if err := json.Unmarshal(b.Bytes(), &d); err != nil || !d.InProgress || d.Records == nil || d.Problems == nil || d.Schema != AuditSchema {
		t.Fatalf("json: %+v %v", d, err)
	}
}

// Pass-1 finding: problem messages quote raw ledger content and must be
// redacted in text and JSON.
func TestAuditProblemMessagesRedacted(t *testing.T) {
	tok := "ghp_" + strings.Repeat("A1b2C3d4", 5)
	probs := []audit.Problem{{Line: 2, Msg: `unknown record type "` + tok + `"`}}
	lg := &audit.Log{Records: []audit.Record{{Seq: 1, Type: audit.TypePlanRefused, Plan: tok, Reason: "x"}}}
	for _, asJSON := range []bool{false, true} {
		var b bytes.Buffer
		if err := WriteAudit(&b, lg, AuditFilter{}, probs, false, asJSON); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), tok) {
			t.Errorf("json=%v: raw secret in audit output:\n%s", asJSON, b.String())
		}
	}
}

// Pass-3 finding: every free-text record field is redacted.
func TestAuditAllFieldsRedacted(t *testing.T) {
	tok := "ghp_" + strings.Repeat("Q1w2E3r4", 5)
	lg := &audit.Log{Records: []audit.Record{
		{Seq: 1, Type: audit.TypeIntent, Plan: "20261129T120000Z-0123456789abcdef", Signal: tok, Member: &audit.Member{PID: 5, Category: tok, Exe: tok, Comm: tok}},
		{Seq: 2, Type: audit.TypeOutcome, Plan: "20261129T120000Z-0123456789abcdef", Outcome: tok, Kind: tok, Digest: tok, Member: &audit.Member{PID: 5, Category: tok}},
		{Seq: 3, Type: audit.TypeApplyEnded, Plan: "20261129T120000Z-0123456789abcdef", Counts: map[string]int{tok: 1}},
	}}
	for _, asJSON := range []bool{false, true} {
		var b bytes.Buffer
		if err := WriteAudit(&b, lg, AuditFilter{}, nil, false, asJSON); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), tok) {
			t.Errorf("json=%v: secret leaked:\n%s", asJSON, b.String())
		}
	}
}

// failAfter succeeds for n writes, then fails (a pipe closed mid-output).
type failAfter struct{ after int }

func (f *failAfter) Write(p []byte) (int, error) {
	if f.after <= 0 {
		return 0, errors.New("broken pipe")
	}
	f.after--
	return len(p), nil
}

// Pass-3 finding: human renderers return the first write error.
func TestHumanRenderersReturnWriteErrors(t *testing.T) {
	c, pol := samplePlanCreated(t, "apply")
	if err := WritePlanPreview(&failAfter{after: 1}, c, pol, ApplyAvailability{}); err == nil {
		t.Error("WritePlanPreview swallowed a write error")
	}
	if err := WritePlanList(&failAfter{}, []PlanRow{{ID: "x"}}, false); err == nil {
		t.Error("WritePlanList swallowed a write error")
	}
	if err := WritePlanList(&failAfter{}, nil, false); err == nil {
		t.Error("WritePlanList (empty) swallowed a write error")
	}
	if err := WritePlanShow(&failAfter{after: 1}, c.Plan, c.Digest, "pending", false); err == nil {
		t.Error("WritePlanShow swallowed a write error")
	}
	if err := WriteAudit(&failAfter{}, auditLog(), AuditFilter{}, nil, false, false); err == nil {
		t.Error("WriteAudit swallowed a write error")
	}
	if err := WriteInvalidPlan(&failAfter{}, "x", "y", false); err == nil {
		t.Error("WriteInvalidPlan swallowed a write error")
	}
}

// Pass-4 finding: --outcome interrupted matches reconciliation records.
func TestAuditFilterInterrupted(t *testing.T) {
	lg := &audit.Log{Records: []audit.Record{
		{Seq: 1, Type: audit.TypeInterrupted, Plan: "p1", Missing: []int{7}},
		{Seq: 2, Type: audit.TypeOutcome, Plan: "p1", Outcome: audit.OutcomeDone, Member: &audit.Member{PID: 8}},
	}}
	var b bytes.Buffer
	if err := WriteAudit(&b, lg, AuditFilter{Outcomes: []string{audit.OutcomeInterrupted}}, nil, false, true); err != nil {
		t.Fatal(err)
	}
	var d AuditDoc
	if err := json.Unmarshal(b.Bytes(), &d); err != nil || len(d.Records) != 1 || d.Records[0].Type != audit.TypeInterrupted {
		t.Fatalf("records = %+v %v", d.Records, err)
	}
}

// Spec 004 T037: the exported audit document builder is exactly what
// `audit --json` writes, so the dashboard shows the same data (CLI output
// unchanged).
func TestBuildAuditDocMatchesWriteAudit(t *testing.T) {
	lg := auditLog()
	probs := []audit.Problem{{Line: 9, Msg: "damaged --token=abcdefghijklmnop1234"}}
	for _, c := range []struct {
		f    AuditFilter
		p    []audit.Problem
		prog bool
	}{{AuditFilter{}, nil, false}, {AuditFilter{Plan: "p1"}, probs, true}} {
		var b bytes.Buffer
		if err := WriteAudit(&b, lg, c.f, c.p, c.prog, true); err != nil {
			t.Fatal(err)
		}
		want, err := json.MarshalIndent(BuildAuditDoc(lg, c.f, c.p, c.prog), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if b.String() != string(want)+"\n" {
			t.Fatalf("builder differs from audit --json:\n%s\nvs\n%s", want, b.String())
		}
	}
	if strings.Contains(string(mustJSON(t, BuildAuditDoc(lg, AuditFilter{}, probs, false))), "abcdefghijklmnop1234") {
		t.Fatal("problem text not redacted")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
