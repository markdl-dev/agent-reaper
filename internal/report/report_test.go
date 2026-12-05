package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

func result(t *testing.T) *classify.Result {
	t.Helper()
	orphan := proc.FakeProcess(100, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@x/mcp-server/index.js"}, "CLAUDECODE")
	other := proc.FakeProcess(101, 1, 501, "/bin/cat", []string{"cat"})
	pol, err := policy.Parse([]byte("version = 1\n[[override]]\nname = \"lab\"\nunprotect_class = \"multiplexer\"\nreason = \"why\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return classify.Classify(proc.NewFakeSnapshot(9, 501, time.Now(), orphan, other), pol)
}

func TestJSONDocument(t *testing.T) {
	var b bytes.Buffer
	if err := WriteJSON(&b, result(t), Filter{}); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m["schema_version"].(float64) != 1 || m["generated_at"] == nil {
		t.Fatalf("top level: %v", m)
	}
	if _, dup := m["GeneratedAt"]; dup {
		t.Fatal("GeneratedAt must not be emitted twice")
	}
	procs := m["processes"].([]any)
	if len(procs) != 1 {
		t.Fatalf("default filter should hide not-agent: %d", len(procs))
	}
	if len(m["policy"].(map[string]any)["overrides"].([]any)) != 1 {
		t.Fatal("overrides missing")
	}
	b.Reset()
	_ = WriteJSON(&b, result(t), Filter{All: true})
	_ = json.Unmarshal(b.Bytes(), &m)
	if len(m["processes"].([]any)) != 2 {
		t.Fatal("--all should include not-agent")
	}
}

func TestTableBannerAndOrder(t *testing.T) {
	var b bytes.Buffer
	if err := WriteTable(&b, result(t), Filter{All: true}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.HasPrefix(out, "WARNING: built-in protections disabled") {
		t.Errorf("banner missing:\n%s", out)
	}
	if strings.Index(out, "orphan-candidate") > strings.Index(out, "not-agent") {
		t.Errorf("orphan candidates must be listed first:\n%s", out)
	}
	if !strings.Contains(out, "read-only") {
		t.Error("footer missing")
	}
}

// R6: explain JSON lists active overrides.
func TestExplainJSONOverrides(t *testing.T) {
	r := result(t)
	var b bytes.Buffer
	if err := WriteExplainJSON(&b, r, r.Items[100]); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	ov, ok := m["policy_overrides"].([]any)
	if !ok || len(ov) != 1 || ov[0].(map[string]any)["name"] != "lab" {
		t.Fatalf("overrides missing: %v", m["policy_overrides"])
	}
}

// Pass 2: secret-shaped executable path segments are redacted in output.
func TestExecutablePathRedacted(t *testing.T) {
	p := proc.FakeProcess(300, 1, 501, "/tmp/sk-proj-ABCDEFGHIJKLMNOPQRSTUV123/tool", []string{"tool"}, "CLAUDECODE")
	r := classify.Classify(proc.NewFakeSnapshot(9, 501, time.Now(), p), nil)
	var b bytes.Buffer
	if err := WriteJSON(&b, r, Filter{All: true}); err != nil {
		t.Fatal(err)
	}
	var e bytes.Buffer
	if err := WriteExplain(&e, r, r.Items[300]); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"json": b.String(), "explain": e.String()} {
		if strings.Contains(out, "sk-proj-ABCDEFGHIJKLMNOPQRSTUV123") {
			t.Errorf("credential path leaked in %s", name)
		}
	}
}

// Pass 4: operator-rule protection sources are shortened in output.
func TestRuleSourceShortened(t *testing.T) {
	home, _ := os.UserHomeDir()
	pol, err := policy.Parse([]byte("version = 1\n[[protect]]\nname = \"keep\"\nrole = \"mcp-server\"\nreason = \"r\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	pol.Source = home + "/.config/agent-reaper/policy.toml"
	p := proc.FakeProcess(400, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@x/mcp-server/index.js"}, "CLAUDECODE")
	r := classify.Classify(proc.NewFakeSnapshot(9, 501, time.Now(), p), pol)
	var j, e bytes.Buffer
	_ = WriteJSON(&j, r, Filter{})
	_ = WriteExplain(&e, r, r.Items[400])
	for name, out := range map[string]string{"json": j.String(), "explain": e.String()} {
		if strings.Contains(out, home+"/.config") {
			t.Errorf("home path leaked in %s", name)
		}
	}
}

// Pass 6: override text is sanitised in every renderer.
func TestOverrideTextSanitised(t *testing.T) {
	pol, err := policy.Parse([]byte("version = 1\n[[override]]\nname = \"lab\"\nunprotect_class = \"multiplexer\"\nreason = \"see ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	p := proc.FakeProcess(500, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@x/mcp-server/index.js"}, "CLAUDECODE")
	r := classify.Classify(proc.NewFakeSnapshot(9, 501, time.Now(), p), pol)
	var j, tb, e, ej bytes.Buffer
	_ = WriteJSON(&j, r, Filter{})
	_ = WriteTable(&tb, r, Filter{})
	_ = WriteExplain(&e, r, r.Items[500])
	_ = WriteExplainJSON(&ej, r, r.Items[500])
	for name, out := range map[string]string{"json": j.String(), "table": tb.String(), "explain": e.String(), "explain-json": ej.String()} {
		if strings.Contains(out, "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123") {
			t.Errorf("override secret leaked in %s", name)
		}
	}
}

// Pass 16: owners render without account-database lookups.
func TestUserNameNoLookup(t *testing.T) {
	t.Setenv("USER", "operator")
	if got := userName(os.Getuid()); got != "operator" {
		t.Errorf("current user: %q", got)
	}
	if got := userName(os.Getuid() + 12345); got != "uid:"+strconv.Itoa(os.Getuid()+12345) {
		t.Errorf("other uid: %q", got)
	}
}

// Pass 17: environment-provided owner names are sanitised.
func TestUserNameEnvSanitised(t *testing.T) {
	for _, bad := range []string{"ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123", "op\x1b[31m", "a b"} {
		t.Setenv("USER", bad)
		t.Setenv("LOGNAME", "")
		if got := userName(os.Getuid()); got != "uid:"+strconv.Itoa(os.Getuid()) {
			t.Errorf("USER=%q rendered as %q", bad, got)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// Pass 20: write failures propagate from text renderers.
func TestRendererWriteErrors(t *testing.T) {
	r := result(t)
	if err := WriteExplain(failWriter{}, r, r.Items[100]); err == nil {
		t.Error("explain must report write errors")
	}
	if err := WriteTable(failWriter{}, r, Filter{}); err == nil {
		t.Error("table must report write errors")
	}
}

// Spec 004 T028: the exported explain document builder is exactly what
// `explain --json` writes, so the dashboard shows the same data (CLI output
// unchanged).
func TestBuildExplainDocumentMatchesExplainJSON(t *testing.T) {
	r := result(t)
	for _, pid := range []int{100, 101} {
		var b bytes.Buffer
		if err := WriteExplainJSON(&b, r, r.Items[pid]); err != nil {
			t.Fatal(err)
		}
		want, err := json.MarshalIndent(BuildExplainDocument(r, r.Items[pid]), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if b.String() != string(want)+"\n" {
			t.Fatalf("pid %d: builder differs from explain --json:\n%s\nvs\n%s", pid, want, b.String())
		}
		var m map[string]any
		if err := json.Unmarshal(b.Bytes(), &m); err != nil || m["process"].(map[string]any)["pid"].(float64) != float64(pid) {
			t.Fatalf("pid %d: explain document wrong: %v", pid, err)
		}
	}
}
