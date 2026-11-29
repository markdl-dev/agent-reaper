package plan

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Store keeps plan files in <state>/plans (mode 0700; files 0600).
type Store struct{ Dir string }

// OpenStore returns the plan store of a validated state directory.
func OpenStore(sd *state.Dir) (*Store, error) {
	dir, err := sd.Subdir("plans")
	if err != nil {
		return nil, err
	}
	return &Store{Dir: dir}, nil
}

// maxPlanBytes bounds a plan file (64 MiB); larger plans are refused on save
// and load. A variable only so tests can lower it.
var maxPlanBytes = 64 << 20

// StoreAt returns the plan store of sd without creating anything; for
// read-only commands. A missing plans directory lists as empty; an existing
// one must be a private directory (not a symlink), like plan creation requires.
func StoreAt(sd *state.Dir) (*Store, error) {
	p := filepath.Join(sd.Path, "plans")
	if err := state.CheckPrivateDirPath(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return &Store{Dir: p}, nil
}

// Save durably writes a new plan file and returns its bytes and digest. An
// existing plan with the same id is never replaced.
func (s *Store) Save(p *Plan) ([]byte, string, error) {
	if !ValidID(p.ID) {
		return nil, "", ErrInvalidID
	}
	raw, err := Encode(p)
	if err != nil {
		return nil, "", err
	}
	if len(raw) > maxPlanBytes {
		return nil, "", fmt.Errorf("plan: %d bytes exceeds the %d-byte limit", len(raw), maxPlanBytes)
	}
	if err := state.WriteFileAtomic(s.Dir, p.ID+".json", raw); err != nil {
		return nil, "", err
	}
	return raw, Digest(raw), nil
}

// Load reads and strictly decodes a plan file. The id is validated before any
// path is built; symlinks and files that are not private regular files owned
// by the invoking user are refused.
func (s *Store) Load(id string) (*Plan, []byte, error) {
	if !ValidID(id) {
		return nil, nil, ErrInvalidID
	}
	path := filepath.Join(s.Dir, id+".json")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("plan %s: %w", id, err)
	}
	defer f.Close()
	if err := state.CheckPrivateOpen(f); err != nil {
		return nil, nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(maxPlanBytes)+1))
	if err != nil {
		return nil, nil, fmt.Errorf("plan %s: %w", id, err)
	}
	if len(raw) > maxPlanBytes {
		return nil, nil, fmt.Errorf("plan %s: file exceeds the %d-byte limit", id, maxPlanBytes)
	}
	p, err := Decode(raw)
	if err != nil {
		return nil, nil, err
	}
	if p.ID != id {
		return nil, nil, errors.New("plan: file name and plan id differ")
	}
	return p, raw, nil
}

// Entry is one file in the plan store; ID is empty for files that are not
// plan files.
type Entry struct {
	Name string
	ID   string
}

// List returns the store's entries sorted by name; temporary files are
// ignored.
func (s *Store) List() ([]Entry, error) {
	des, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp") {
			continue
		}
		e := Entry{Name: name}
		if id, ok := strings.CutSuffix(name, ".json"); ok && ValidID(id) && de.Type().IsRegular() {
			e.ID = id
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
