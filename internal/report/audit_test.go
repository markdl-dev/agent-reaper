package report

import (
	"bytes"
	"encoding/json"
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
