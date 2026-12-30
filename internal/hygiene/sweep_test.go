package hygiene

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tree(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(d+"/.claude", 0700); err != nil {
		t.Fatal(err)
	}
	for p, data := range map[string]string{"private-name": "ordinary", ".claude/private-name": "tool"} {
		if err = os.WriteFile(d+"/"+p, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return d
}
func TestSweepCoverage(t *testing.T) {
	d := tree(t)
	limits := Limits{Entries: 10, Depth: 3, Budget: time.Second}
	scan := func() Inventory { return Sweep(context.Background(), []string{d}, limits).Roots[0] }
	a := scan()
	if !a.Complete || a.Logical != 12 || a.Files != 2 || a.Total == 0 || len(a.Largest) != 2 || len(a.Groups) != 2 || a.Largest[0].Attribution.Agent != "unknown" {
		t.Fatalf("%+v", a)
	}
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), "private-name") || strings.Contains(string(b), d) {
		t.Fatal("path exposed")
	}
	limits.Depth = 1
	if scan().Gaps["depth"] == 0 {
		t.Fatal("depth")
	}
	limits.Depth = 3
	limits.Entries = 1
	if x := scan(); x.Complete || x.Entries != 1 || x.Gaps["entries"] == 0 {
		t.Fatal(x)
	}
	limits.Entries = 10
	if err := os.Link(d+"/private-name", d+"/other"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(d, d+"/cycle"); err != nil {
		t.Fatal(err)
	}
	if x := scan(); x.Complete || x.Logical != 12 || x.Gaps["link"] != 1 || x.Gaps["hardlink"] == 0 {
		t.Fatal(x)
	}
	if x := Sweep(context.Background(), []string{d + "/cycle/.claude"}, limits).Roots[0]; x.Complete || x.Files != 0 {
		t.Fatal(x)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Sweep(ctx, []string{d}, limits).Roots[0].Complete {
		t.Fatal("cancel")
	}
}

func TestSweepTriggers(t *testing.T) {
	for _, tc := range []struct {
		free int64
		tier string
		scan bool
	}{{4, "critical", true}, {14, "warning", true}, {20, "ok", false}} {
		r := Inventory{Total: 100, Available: tc.free, CapacityKnown: true}
		if scan := r.trigger(Limits{Pressure: "warning"}); scan != tc.scan || r.Tier != tc.tier {
			t.Fatal(r)
		}
		if r.trigger(Limits{Pressure: "critical"}) != (tc.tier == "critical") {
			t.Fatal(r)
		}
		if r.trigger(Limits{BelowBytes: tc.free}) {
			t.Fatal("strict boundary")
		}
	}
}
func TestSweepProtectedAndBounded(t *testing.T) {
	d := tree(t)
	if err := os.MkdirAll(d+"/.git/objects", 0700); err != nil {
		t.Fatal(err)
	}
	l := Limits{Depth: 10, Entries: 2, Budget: time.Second}
	s := Sweep(context.Background(), []string{d, d + "/.git/objects", d}, l)
	if s.Roots[1].Gaps["protected"] == 0 || s.Roots[2].Entries != 0 || s.Roots[2].Complete {
		t.Fatal(s)
	}
	l.Budget = time.Nanosecond
	if !Sweep(context.Background(), []string{d}, l).TimedOut {
		t.Fatal("timeout")
	}
}
func TestSweepAttributionJoin(t *testing.T) {
	d := tree(t)
	l := Limits{Depth: 10, Entries: 10, Budget: time.Second}
	r := Sweep(context.Background(), []string{d}, l).Roots[0]
	id := r.Largest[0].ID
	r.Attribute([]Observation{{Target: id, Agent: "a", Project: "b", Session: "c", RecordProcess: "p", LiveProcess: "p", HandleTarget: id, At: r.At}})
	if r.Largest[0].Attribution.Confidence != "corroborated" || r.Largest[1].Attribution.Confidence != "unknown" {
		t.Fatal(r)
	}
}
