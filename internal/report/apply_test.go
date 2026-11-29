package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/execute"
)

func TestApplyRendering(t *testing.T) {
	tok := "ghp_" + strings.Repeat("T1y2U3i4", 5)
	res := &execute.Result{Plan: "20261129T120000Z-0123456789abcdef", Counts: map[string]int{"done": 1, "skipped": 1},
		Members: []execute.MemberResult{{PID: 100, Name: "node", Category: "orphans", Outcome: "done", Reason: "exited"},
			{PID: 101, Name: "sleep", Category: "orphans", Outcome: "skipped", Reason: "busy --token=" + tok}}}
	var b bytes.Buffer
	if err := WriteApply(&b, res, true, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "done=1 skipped=1") || strings.Contains(b.String(), tok) {
		t.Fatalf("text:\n%s", b.String())
	}
	b.Reset()
	if err := WriteApply(&b, res, false, true); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(b.Bytes(), &d); err != nil || d["schema"] != ApplyResultSchema || d["completed"] != false {
		t.Fatalf("json: %v %v", d, err)
	}
	b.Reset()
	_ = WriteRefusal(&b, "x", "wrong digest", true)
	if !strings.Contains(b.String(), `"refused": "wrong digest"`) {
		t.Fatalf("refusal json: %s", b.String())
	}
	if err := WriteApply(&failAfter{}, res, true, false); err == nil {
		t.Fatal("write error swallowed")
	}
}
