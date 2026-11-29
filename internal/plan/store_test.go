package plan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/state"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, err := state.Open(d, false)
	if err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(sd)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStoreSaveLoad(t *testing.T) {
	s := newStore(t)
	p := samplePlan()
	raw, digest, err := s.Save(p)
	if err != nil {
		t.Fatal(err)
	}
	if digest != Digest(raw) {
		t.Fatal("Save digest mismatch")
	}
	q, raw2, err := s.Load(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if Digest(raw2) != digest || q.ID != p.ID || q.MemberPIDs()[0] != 100 {
		t.Fatal("load round trip")
	}
	if _, _, err := s.Save(p); err == nil {
		t.Fatal("saving the same id twice must fail")
	}
}

func TestStoreRefusesUnsafeFiles(t *testing.T) {
	s := newStore(t)
	p := samplePlan()
	if _, _, err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir, p.ID+".json")

	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(p.ID); err == nil {
		t.Error("0644 plan file must be refused")
	}
	_ = os.Chmod(path, 0o600)

	other := samplePlan()
	other.ID = "20261129T100000Z-fedcba9876543210"
	if _, _, err := s.Save(other); err != nil {
		t.Fatal(err)
	}
	otherPath := filepath.Join(s.Dir, other.ID+".json")
	_ = os.Remove(otherPath)
	if err := os.Symlink(path, otherPath); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Load(other.ID); err == nil {
		t.Error("symlinked plan file must be refused")
	}
	for _, bad := range []string{"../../etc/passwd", "x", ""} {
		if _, _, err := s.Load(bad); !errors.Is(err, ErrInvalidID) {
			t.Errorf("Load(%q) = %v, want ErrInvalidID", bad, err)
		}
	}
}

func TestStoreList(t *testing.T) {
	s := newStore(t)
	p := samplePlan()
	if _, _, err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(s.Dir, "notes.txt"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(s.Dir, "."+p.ID+".json.abcd.tmp"), []byte("x"), 0o600)
	entries, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids, invalid []string
	for _, e := range entries {
		if e.ID != "" {
			ids = append(ids, e.ID)
		} else {
			invalid = append(invalid, e.Name)
		}
	}
	if len(ids) != 1 || ids[0] != p.ID {
		t.Fatalf("ids = %v", ids)
	}
	if len(invalid) != 1 || invalid[0] != "notes.txt" {
		t.Fatalf("invalid = %v (temp files must be ignored)", invalid)
	}
}

// Pass-8 findings: a symlinked plans directory is refused by read-only
// views, and the size limit is enforced on save and load (no truncation).
func TestStoreAtRefusesSymlinkedDir(t *testing.T) {
	d := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	sd, _ := state.Open(d, false)
	elsewhere := t.TempDir()
	_ = os.Chmod(elsewhere, 0o700)
	if err := os.Symlink(elsewhere, filepath.Join(d, "plans")); err != nil {
		t.Fatal(err)
	}
	if _, err := StoreAt(sd); err == nil {
		t.Fatal("symlinked plans dir accepted")
	}
	if err := os.Remove(filepath.Join(d, "plans")); err != nil {
		t.Fatal(err)
	}
	if s, err := StoreAt(sd); err != nil || s == nil {
		t.Fatalf("missing plans dir must list as empty: %v", err)
	}
}

func TestPlanSizeLimit(t *testing.T) {
	s := newStore(t)
	orig := maxPlanBytes
	t.Cleanup(func() { maxPlanBytes = orig })
	p := samplePlan()
	raw, _ := Encode(p)
	maxPlanBytes = len(raw) - 1
	if _, _, err := s.Save(p); err == nil {
		t.Fatal("oversized plan saved")
	}
	maxPlanBytes = len(raw)
	if _, _, err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	maxPlanBytes = len(raw) - 1
	if _, _, err := s.Load(p.ID); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("oversized plan file loaded: %v", err)
	}
}
