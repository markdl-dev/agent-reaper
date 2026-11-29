// Package plan builds, encodes and stores cleanup plans (spec FR-001…FR-019;
// research R1–R4; data-model.md Plan.*). Building a plan never signals a
// process; the plan file's exact bytes are what the digest covers.
package plan

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

// Plan kinds and actions (data-model.md Plan.kind, Plan.action).
const (
	KindCleanup        = audit.KindCleanup
	KindEscalation     = audit.KindEscalation
	ActionGracefulStop = "graceful-stop"
	ActionForcedStop   = "forced-stop"
)

// ErrInvalidID is returned for plan ids that do not match the id format.
var ErrInvalidID = errors.New("invalid plan id")

var idRE = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{16}$`)

// ValidID reports whether id has the plan id format (data-model.md Plan.id).
func ValidID(id string) bool { return idRE.MatchString(id) }

// NewID returns a fresh plan id for creation time now.
func NewID(now time.Time) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("plan: crypto/rand: " + err.Error())
	}
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b[:])
}

// Duration encodes as a Go duration string (data-model.md Plan.wait).
type Duration time.Duration

// MarshalJSON implements json.Marshaler.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Identity is a member's identity snapshot (data-model.md Member.identity).
// Raw executable path and command name are stored only as hashes; Exe and
// Comm are the redacted display forms.
type Identity struct {
	PID      int       `json:"pid"`
	Start    time.Time `json:"start"`
	UID      int       `json:"uid"`
	Exe      string    `json:"exe"`
	ExeHash  string    `json:"exe_hash"`
	Comm     string    `json:"comm"`
	CommHash string    `json:"comm_hash"`
	PPID     int       `json:"ppid"`
	PGID     int       `json:"pgid"`
}

// NewIdentity builds a snapshot from raw values and their display forms.
func NewIdentity(pid int, start time.Time, uid int, rawExe, rawComm string, ppid, pgid int, displayExe, displayComm string) Identity {
	return Identity{PID: pid, Start: start.UTC(), UID: uid, Exe: displayExe, ExeHash: hashString(rawExe),
		Comm: displayComm, CommHash: hashString(rawComm), PPID: ppid, PGID: pgid}
}

// MatchesExe reports whether rawExe is the snapshot's executable.
func (i Identity) MatchesExe(rawExe string) bool { return hashString(rawExe) == i.ExeHash }

// MatchesComm reports whether rawComm is the snapshot's command name.
func (i Identity) MatchesComm(rawComm string) bool { return hashString(rawComm) == i.CommHash }

// Match compares a live observation with the snapshot (spec FR-025): pid,
// start time, owner, executable, command name and process group. Ancestry is
// checked separately. It returns false and the first difference.
func (i Identity) Match(pid, uid, pgid int, start time.Time, exe, comm string) (bool, string) {
	switch {
	case pid != i.PID:
		return false, "process id differs"
	case !start.Equal(i.Start):
		return false, "start time differs (process id reused)"
	case uid != i.UID:
		return false, "owner differs"
	case exe == "" || !i.MatchesExe(exe):
		return false, "executable differs or cannot be read"
	case !i.MatchesComm(comm):
		return false, "command name differs (program replaced)"
	case pgid != i.PGID:
		return false, "process group differs"
	}
	return true, ""
}

// Member is one process in a target tree (data-model.md Member.*).
type Member struct {
	Identity Identity            `json:"identity"`
	Category policy.Category     `json:"category"`
	Role     string              `json:"role"`
	Harness  string              `json:"harness"`
	Reason   string              `json:"reason"`
	Evidence []classify.Evidence `json:"evidence"`
}

// Measurement is one stability sample of a runaway tree root (data-model.md
// Tree.measurements). A nil value means unobservable.
type Measurement struct {
	RSSKiB     *int64   `json:"rss_kib"`
	CPUPercent *float64 `json:"cpu_percent"`
	OpenFiles  *int     `json:"open_files"`
	Exceeded   []string `json:"exceeded"`
}

// Tree is a target tree (data-model.md Tree.*); Members are root first, then
// breadth-first.
type Tree struct {
	Category     policy.Category `json:"category"`
	Root         int             `json:"root"`
	Runaway      bool            `json:"runaway"`
	Measurements []Measurement   `json:"measurements"`
	Members      []Member        `json:"members"`
}

// Candidate is a report-only or excluded process (data-model.md Candidate.*).
type Candidate struct {
	PID      int             `json:"pid"`
	Name     string          `json:"name"`
	Category policy.Category `json:"category,omitempty"`
	Verdict  string          `json:"verdict"`
	Reason   string          `json:"reason"`
}

// Plan is a persisted cleanup plan (data-model.md Plan.*).
type Plan struct {
	V                 int               `json:"v"`
	ID                string            `json:"id"`
	Kind              string            `json:"kind"`
	SourcePlan        string            `json:"source_plan,omitempty"`
	Created           time.Time         `json:"created"`
	Expires           time.Time         `json:"expires"`
	User              audit.User        `json:"user"`
	ToolVersion       string            `json:"tool_version"`
	Platform          string            `json:"platform"`
	PolicyFingerprint string            `json:"policy_fingerprint"`
	Overrides         []policy.Override `json:"overrides"`
	Action            string            `json:"action"`
	Wait              Duration          `json:"wait"`
	Trees             []Tree            `json:"trees"`
	ReportOnly        []Candidate       `json:"report_only"`
	Excluded          []Candidate       `json:"excluded"`
}

// normalize makes nil lists empty and times UTC so encoding is canonical.
func (p *Plan) normalize() {
	p.Created, p.Expires = p.Created.UTC(), p.Expires.UTC()
	if p.Overrides == nil {
		p.Overrides = []policy.Override{}
	}
	if p.Trees == nil {
		p.Trees = []Tree{}
	}
	if p.ReportOnly == nil {
		p.ReportOnly = []Candidate{}
	}
	if p.Excluded == nil {
		p.Excluded = []Candidate{}
	}
	for i := range p.Trees {
		t := &p.Trees[i]
		if t.Measurements == nil {
			t.Measurements = []Measurement{}
		}
		for j := range t.Measurements {
			if t.Measurements[j].Exceeded == nil {
				t.Measurements[j].Exceeded = []string{}
			}
		}
		for j := range t.Members {
			m := &t.Members[j]
			m.Identity.Start = m.Identity.Start.UTC()
			if m.Evidence == nil {
				m.Evidence = []classify.Evidence{}
			}
		}
	}
}

// Encode returns the canonical encoding of p (the plan file's content).
func Encode(p *Plan) ([]byte, error) {
	p.normalize()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Decode strictly parses a plan file: unknown fields, trailing data and any
// non-canonical encoding (re-encoding must reproduce the exact bytes) are
// errors.
func Decode(b []byte) (*Plan, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("plan: malformed: %w", err)
	}
	if dec.More() {
		return nil, errors.New("plan: trailing data")
	}
	again, err := Encode(&p)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(again, b) {
		return nil, errors.New("plan: file is not in canonical form")
	}
	if p.V != 1 {
		return nil, fmt.Errorf("plan: unsupported version %d", p.V)
	}
	if !ValidID(p.ID) {
		return nil, ErrInvalidID
	}
	return &p, nil
}

// Digest is the lowercase hex SHA-256 of a plan file's bytes (research R3).
func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// MemberPIDs lists every member pid in plan order.
func (p *Plan) MemberPIDs() []int {
	var out []int
	for _, t := range p.Trees {
		for _, m := range t.Members {
			out = append(out, m.Identity.PID)
		}
	}
	return out
}

// Categories lists the distinct categories of every tree and member.
func (p *Plan) Categories() []policy.Category {
	seen := map[policy.Category]bool{}
	var out []policy.Category
	add := func(c policy.Category) {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, t := range p.Trees {
		add(t.Category)
		for _, m := range t.Members {
			add(m.Category)
		}
	}
	return out
}
