package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// FileName is the ledger's name inside the state directory.
const FileName = "audit.jsonl"

// HeadName is the ledger anchor: the last durably appended sequence number
// and line hash, kept outside the truncatable chain so that removing whole
// trailing records (or the whole ledger) is detected.
const HeadName = "audit.head"

type head struct {
	V    int    `json:"v"`
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
}

// Ledger reads and appends the audit ledger. Appends must happen while the
// caller holds the state lock.
type Ledger struct {
	Path string
	Now  func() time.Time
	User User
	Sync func(*os.File) error
}

// New returns the ledger of a validated state directory.
func New(sd *state.Dir) *Ledger {
	uid := os.Getuid()
	return &Ledger{
		Path: filepath.Join(sd.Path, FileName),
		Now:  time.Now,
		// Never consult account databases (NSS can reach the network).
		User: User{UID: uid, Name: display.UserName(uid)},
		Sync: state.FullSync,
	}
}

// Problem is an integrity problem at a 1-based line.
type Problem struct {
	Line int    `json:"line"`
	Msg  string `json:"problem"`
	// Transient marks states a concurrent append can produce (ledger ahead of
	// the anchor, anchor not yet written); readers may retry them while a
	// writer holds the state lock. Every other problem is permanent damage.
	Transient bool `json:"-"`
}

// OnlyTransient reports whether every problem is transient (a partial tail
// is also a state a concurrent append produces).
func (lg *Log) OnlyTransient() bool {
	for _, p := range lg.Problems {
		if !p.Transient {
			return false
		}
	}
	return true
}

// Log is a parsed ledger.
type Log struct {
	Records     []Record
	Lines       []int // 1-based line number of each record
	Problems    []Problem
	PartialTail bool // the file ends without a newline (incomplete last write)
	TailLine    int
	size        int64
	lastHash    string
	nextSeq     int64
}

// Intact reports whether the ledger has no problems and no partial tail.
func (lg *Log) Intact() bool { return len(lg.Problems) == 0 && !lg.PartialTail }

func lineHash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// Read parses and verifies the ledger. A missing ledger is empty. Integrity
// problems are reported in the Log, not as an error; errors mean the ledger
// could not be read at all (including symlinks or non-private files).
func (l *Ledger) Read() (*Log, error) {
	lg := &Log{nextSeq: 1}
	// The anchor is read before the ledger: a concurrent append can then only
	// make the ledger look ahead of the anchor (tolerated by one record),
	// never truncated.
	anc, err := l.loadAnchor()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(l.Path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		anc.compare(lg, nil)
		return lg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("audit ledger %s: %w", l.Path, err)
	}
	defer f.Close()
	if err := state.CheckPrivateOpen(f); err != nil {
		return nil, fmt.Errorf("audit ledger: %w", err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("audit ledger %s: %w", l.Path, err)
	}
	lg.size = int64(len(raw))
	lines := bytes.Split(raw, []byte("\n"))
	if last := lines[len(lines)-1]; len(last) > 0 {
		lg.PartialTail = true
		lg.TailLine = len(lines)
	}
	lines = lines[:len(lines)-1] // the element after the final newline (or the partial tail)
	prev := ""
	hashes := make([]string, len(lines)) // line hash by 1-based line number - 1
	for i, line := range lines {
		n := i + 1
		hashes[i] = lineHash(line)
		r, perr := parseLine(line)
		switch {
		case perr != nil:
			lg.Problems = append(lg.Problems, Problem{Line: n, Msg: perr.Error()})
		case r.Seq != lg.nextSeq:
			lg.Problems = append(lg.Problems, Problem{Line: n, Msg: fmt.Sprintf("sequence %d, expected %d", r.Seq, lg.nextSeq)})
		case r.Prev != prev:
			lg.Problems = append(lg.Problems, Problem{Line: n, Msg: "hash chain broken (previous line changed, removed or reordered)"})
		default:
			lg.Records = append(lg.Records, *r)
			lg.Lines = append(lg.Lines, n)
		}
		if r != nil && r.Seq >= lg.nextSeq {
			lg.nextSeq = r.Seq + 1
		} else if r == nil {
			lg.nextSeq++
		}
		prev = lineHash(line)
	}
	lg.lastHash = prev
	anc.compare(lg, hashes)
	return lg, nil
}

func (l *Ledger) headPath() string { return filepath.Join(filepath.Dir(l.Path), HeadName) }

// anchor is the parsed audit.head (missing or malformed noted).
type anchor struct {
	h         head
	missing   bool
	malformed bool
}

// loadAnchor reads audit.head; unreadable or non-private anchors are errors.
func (l *Ledger) loadAnchor() (*anchor, error) {
	f, err := os.OpenFile(l.headPath(), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return &anchor{missing: true}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("audit ledger anchor: %w", err)
	}
	defer f.Close()
	if err := state.CheckPrivateOpen(f); err != nil {
		return nil, fmt.Errorf("audit ledger anchor: %w", err)
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return nil, fmt.Errorf("audit ledger anchor: %w", err)
	}
	var h head
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	err = dec.Decode(&h)
	oversized := len(b) > 4096
	trailing := err == nil && len(bytes.TrimSpace(b[dec.InputOffset():])) > 0
	if err != nil || oversized || trailing || h.V != 1 || h.Seq < 1 || !hex64.MatchString(h.Hash) {
		return &anchor{malformed: true}, nil
	}
	return &anchor{h: h}, nil
}

// compare checks the complete lines against the anchor. The ledger may be at
// most one record ahead of the anchor (crash between append and anchor
// update); an anchor ahead of the ledger, a mismatching anchored line, a
// rolled-back anchor, or a missing anchor for more than one record is damage.
func (a *anchor) compare(lg *Log, hashes []string) {
	n := int64(len(hashes))
	h := a.h
	switch {
	case a.missing:
		if n > 1 {
			lg.Problems = append(lg.Problems, Problem{Line: int(n), Msg: "ledger anchor missing (audit.head); trailing records may have been removed", Transient: true})
		}
		return
	case a.malformed:
		lg.Problems = append(lg.Problems, Problem{Line: int(n), Msg: "ledger anchor (audit.head) is malformed"})
		return
	}
	switch {
	case h.Seq > n:
		lg.Problems = append(lg.Problems, Problem{Line: int(n), Msg: fmt.Sprintf("ledger truncated: anchor records %d record(s), ledger has %d", h.Seq, n)})
	case h.Seq < n-1:
		lg.Problems = append(lg.Problems, Problem{Line: int(n), Msg: fmt.Sprintf("ledger anchor is stale (%d of %d records); the anchor was rolled back", h.Seq, n), Transient: true})
	case hashes[h.Seq-1] != h.Hash:
		lg.Problems = append(lg.Problems, Problem{Line: int(h.Seq), Msg: "ledger record differs from its anchor (record edited)"})
	}
}

// writeAnchor durably records the last appended record.
func (l *Ledger) writeAnchor(seq int64, hash string) error {
	b, err := json.Marshal(head{V: 1, Seq: seq, Hash: hash})
	if err != nil {
		return err
	}
	return state.ReplaceFileAtomic(filepath.Dir(l.Path), HeadName, b)
}

func parseLine(line []byte) (*Record, error) {
	if len(line) == 0 {
		return nil, errors.New("empty line")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var r Record
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("malformed record: %v", err)
	}
	// Only whitespace may follow the record (Decoder.More is false before a
	// stray '}' or ']' at top level, so check the remaining bytes directly).
	if rest := bytes.TrimSpace(line[dec.InputOffset():]); len(rest) > 0 {
		return nil, errors.New("trailing data after record")
	}
	if r.V != 1 {
		return &r, fmt.Errorf("unsupported record version %d", r.V)
	}
	if err := r.validate(); err != nil {
		return &r, err
	}
	return &r, nil
}

// Append durably appends r to the ledger after lg (which must be the caller's
// current, intact view, read while holding the state lock). On success lg is
// updated; on any error the record must be treated as not stored.
func (l *Ledger) Append(lg *Log, r Record) error {
	if !lg.Intact() {
		return errors.New("audit ledger is damaged; refusing to append")
	}
	r.V, r.Seq, r.Time, r.User, r.Prev = 1, lg.nextSeq, l.Now().UTC(), l.User, lg.lastHash
	if err := r.validate(); err != nil {
		return fmt.Errorf("audit: invalid record: %w", err)
	}
	line, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("audit: encode: %w", err)
	}
	f, err := os.OpenFile(l.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("audit ledger %s: %w", l.Path, err)
	}
	defer f.Close()
	if err := state.CheckPrivateOpen(f); err != nil {
		return fmt.Errorf("audit ledger: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		return fmt.Errorf("audit ledger: %w", err)
	}
	if fi.Size() != lg.size {
		return fmt.Errorf("audit ledger changed since it was read (%d bytes, expected %d)", fi.Size(), lg.size)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("audit ledger write: %w", err)
	}
	if err := l.Sync(f); err != nil {
		return fmt.Errorf("audit ledger flush: %w", err)
	}
	if lg.size == 0 {
		if err := state.SyncDir(filepath.Dir(l.Path)); err != nil {
			return fmt.Errorf("audit ledger directory flush: %w", err)
		}
	}
	if err := l.writeAnchor(r.Seq, lineHash(line)); err != nil {
		return fmt.Errorf("audit ledger anchor: %w", err)
	}
	lg.Records = append(lg.Records, r)
	lg.Lines = append(lg.Lines, len(lg.Lines)+len(lg.Problems)+1)
	lg.size += int64(len(line) + 1)
	lg.lastHash = lineHash(line)
	lg.nextSeq++
	return nil
}
