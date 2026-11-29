package plan

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

var created = time.Date(2026, 11, 29, 10, 0, 0, 123456789, time.UTC)

func samplePlan() *Plan {
	start := time.Date(2026, 11, 29, 9, 0, 0, 1000, time.UTC)
	return &Plan{
		V: 1, ID: "20261129T100000Z-0123456789abcdef", Kind: KindCleanup,
		Created: created, Expires: created.Add(15 * time.Minute),
		User: audit.User{UID: 501, Name: "tester"}, ToolVersion: "dev", Platform: "darwin",
		PolicyFingerprint: strings.Repeat("ab", 32), Action: ActionGracefulStop, Wait: Duration(10 * time.Second),
		Trees: []Tree{{
			Category: policy.CategoryOrphans, Root: 100,
			Members: []Member{{
				Identity: NewIdentity(100, start, 501, "/Users/u/.local/bin/helper", "helper", 1, 100, "~/.local/bin/helper", "helper"),
				Category: policy.CategoryOrphans, Role: "helper", Harness: "claude-code", Reason: "detached idle worker",
				Evidence: []classify.Evidence{{Code: "idle", Fact: "CPU 0.0%", Source: "ps-sample", Effect: classify.Supports}},
			}},
		}},
		Excluded: []Candidate{{PID: 200, Name: "node", Verdict: "protected", Reason: "live parent session"}},
	}
}

func TestEncodeCanonicalRoundTrip(t *testing.T) {
	p := samplePlan()
	b, err := Encode(p)
	if err != nil {
		t.Fatal(err)
	}
	q, err := Decode(b)
	if err != nil {
		t.Fatalf("decode own encoding: %v", err)
	}
	b2, _ := Encode(q)
	if !bytes.Equal(b, b2) {
		t.Fatal("encoding is not canonical")
	}
	if q.ReportOnly == nil || q.Excluded == nil || q.Overrides == nil {
		t.Fatal("empty lists must decode as empty, not nil")
	}
	sum := sha256.Sum256(b)
	if Digest(b) != hex.EncodeToString(sum[:]) {
		t.Fatal("digest must be sha256 of the file bytes")
	}
}

func TestDecodeRejectsNonCanonical(t *testing.T) {
	b, _ := Encode(samplePlan())
	cases := map[string][]byte{
		"edited byte":    bytes.Replace(b, []byte(`"helper"`), []byte(`"helpex"`), 1),
		"unknown field":  bytes.Replace(b, []byte(`{"v":1,`), []byte(`{"v":1,"extra":1,`), 1),
		"duplicate key":  bytes.Replace(b, []byte(`{"v":1,`), []byte(`{"v":1,"v":1,`), 1),
		"whitespace":     bytes.Replace(b, []byte(`{"v":1,`), []byte(`{"v": 1,`), 1),
		"trailing data":  append(append([]byte{}, b...), []byte(` {}`)...),
		"reordered keys": bytes.Replace(b, []byte(`"v":1,"id":`), []byte(`"id":`), 1),
	}
	for name, mut := range cases {
		if bytes.Equal(mut, b) {
			t.Fatalf("%s: mutation did not apply", name)
		}
		if name == "edited byte" {
			// Still canonical JSON, so it decodes; the digest is what catches it.
			if Digest(mut) == Digest(b) {
				t.Fatal("edited plan kept its digest")
			}
			continue
		}
		if _, err := Decode(mut); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestIDValidation(t *testing.T) {
	id := NewID(created)
	if !ValidID(id) || !strings.HasPrefix(id, "20261129T100000Z-") {
		t.Fatalf("NewID = %q", id)
	}
	if NewID(created) == id {
		t.Fatal("ids must be unique")
	}
	for _, bad := range []string{"", "../x", "20261129T100000Z-0123456789abcdeg", "20261129T100000Z-0123456789abcdef/..",
		"20261129T100000Z-0123456789ABCDEF", "x20261129T100000Z-0123456789abcdef", "20261129T100000Z-0123456789abcdef\n"} {
		if ValidID(bad) {
			t.Errorf("ValidID(%q) = true", bad)
		}
	}
}

func TestIdentityNeverStoresRawPaths(t *testing.T) {
	b, _ := Encode(samplePlan())
	if bytes.Contains(b, []byte("/Users/u/")) {
		t.Fatal("raw executable path leaked into the plan file")
	}
	id := samplePlan().Trees[0].Members[0].Identity
	if !id.MatchesExe("/Users/u/.local/bin/helper") || id.MatchesExe("/Users/u/.local/bin/other") {
		t.Fatal("exe hash comparison broken")
	}
	if !id.MatchesComm("helper") || id.MatchesComm("helpex") {
		t.Fatal("comm hash comparison broken")
	}
}

func TestMemberPIDs(t *testing.T) {
	p := samplePlan()
	p.Trees = append(p.Trees, Tree{Category: policy.CategoryBrowsers, Root: 300, Members: []Member{
		{Identity: Identity{PID: 300}}, {Identity: Identity{PID: 301}}}})
	got := p.MemberPIDs()
	if len(got) != 3 || got[0] != 100 || got[1] != 300 || got[2] != 301 {
		t.Fatalf("MemberPIDs = %v", got)
	}
}
