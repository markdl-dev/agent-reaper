package report

import (
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
)

// AncestorJSON is one link of the ancestry chain.
type AncestorJSON struct {
	PID     int    `json:"pid"`
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Role    string `json:"role"`
}

// ExplainDocument is the JSON form of `explain`.
type ExplainDocument struct {
	SchemaVersion int               `json:"schema_version"`
	Process       ProcessJSON       `json:"process"`
	Ancestry      []AncestorJSON    `json:"ancestry"`
	EnvKeyCount   int               `json:"env_key_count"`
	PolicySource  string            `json:"policy_source"`
	Overrides     []policy.Override `json:"policy_overrides"`
}

func ancestry(r *classify.Result, pid int) []AncestorJSON {
	out := []AncestorJSON{}
	for _, a := range r.Snapshot.Ancestors(pid) {
		aj := AncestorJSON{PID: a.PID, Name: displayPath(path.Base(a.Executable))}
		if ai := r.Items[a.PID]; ai != nil {
			aj.Harness, aj.Role = string(ai.Harness), string(ai.Role)
		}
		out = append(out, aj)
	}
	return out
}

// BuildExplainDocument builds the explain document (redacted, as every
// renderer's input is); the dashboard renders the same document (spec 004).
func BuildExplainDocument(r *classify.Result, it *classify.Item) ExplainDocument {
	return ExplainDocument{
		SchemaVersion: SchemaVersion,
		Process:       ToProcessJSON(r, it),
		Ancestry:      ancestry(r, it.Process.PID),
		EnvKeyCount:   len(it.Process.EnvKeys),
		PolicySource:  displayPath(r.Policy.Source),
		Overrides:     SanitizedOverrides(r.Policy.Overrides),
	}
}

// WriteExplainJSON writes the explain document.
func WriteExplainJSON(w io.Writer, r *classify.Result, it *classify.Item) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(BuildExplainDocument(r, it))
}

// WriteExplain writes a human-readable explanation.
func WriteExplain(w io.Writer, r *classify.Result, it *classify.Item) error {
	ew := &errWriter{w: w}
	w = ew
	p := it.Process
	if b := OverrideBanner(r.Policy); b != "" {
		fmt.Fprint(w, b+"\n")
	}
	fmt.Fprintf(w, "Process %d  %s\n", p.PID, displayPath(p.Executable))
	fmt.Fprintf(w, "  started   %s (age %s)\n", p.StartTime.Local().Format(time.RFC3339), fmtAge(r.Snapshot.Taken.Sub(p.StartTime)))
	fmt.Fprintf(w, "  owner     %s (uid %d)\n", userName(p.UID), p.UID)
	fmt.Fprintf(w, "  parent    %d   group %d   tty %v   state %s\n", p.PPID, p.PGID, p.HasTTY, p.State)
	fmt.Fprintf(w, "  memory    %s   cpu %s\n", fmtRSS(p.RSSKiB), fmtCPU(p.CPUPercent))
	if len(p.Argv) > 0 {
		fmt.Fprintf(w, "  command   %s\n", strings.Join(p.Argv, " "))
	}
	if !p.DetailsReadable {
		fmt.Fprintf(w, "  details   unavailable: %s\n", p.ReadError)
	} else {
		fmt.Fprintf(w, "  env       %d variable names (values never read except allowlisted identifiers)\n", len(p.EnvKeys))
	}
	if p.ServiceLabel != "" {
		fmt.Fprintf(w, "  service   %s\n", displayPath(p.ServiceLabel))
	}
	fmt.Fprintln(w, "\nAncestry:")
	chain := ancestry(r, p.PID)
	if len(chain) == 0 {
		fmt.Fprintln(w, "  (none observable)")
	}
	for _, a := range chain {
		fmt.Fprintf(w, "  %d %s [%s/%s]\n", a.PID, a.Name, a.Harness, a.Role)
	}
	fmt.Fprintf(w, "\nRecognition: %s / %s", it.Harness, it.Role)
	if it.Rule != "" {
		fmt.Fprintf(w, " (rule %s)", displayPath(it.Rule))
	}
	fmt.Fprintf(w, "\nLineage: %s   Activity: %s\n", it.Lineage, it.Activity)
	prot, evidence, missing := sanitized(it)
	fmt.Fprintf(w, "\nVerdict: %s\nReason:  %s\n", strings.ToUpper(it.Verdict), displayPath(it.Reason))
	if prot != nil {
		fmt.Fprintf(w, "Protection: class %s", prot.Class)
		if prot.Rule != "" {
			fmt.Fprintf(w, ", rule %s", prot.Rule)
		}
		fmt.Fprintf(w, " (source %s)\n", prot.Source)
	}
	if it.TreeRoot != 0 {
		fmt.Fprintf(w, "Orphan tree root: %d\n", it.TreeRoot)
	}
	fmt.Fprintln(w, "\nEvidence:")
	if len(evidence) == 0 {
		fmt.Fprintln(w, "  (none)")
	}
	for _, e := range evidence {
		mark := "+"
		if e.Effect == classify.Blocks {
			mark = "-"
		}
		fmt.Fprintf(w, "  %s [%s] %s (%s)\n", mark, e.Code, e.Fact, e.Source)
	}
	if len(missing) > 0 {
		fmt.Fprintln(w, "\nMissing evidence:")
		for _, e := range missing {
			fmt.Fprintf(w, "  ? [%s] %s (%s)\n", e.Code, e.Fact, e.Source)
		}
	}
	fmt.Fprintln(w, "\nread-only: no process was signalled and no file was changed.")
	return ew.err
}

func fmtCPU(v *float64) string {
	if v == nil {
		return "?"
	}
	return fmt.Sprintf("%.1f%%", *v)
}

// errWriter records the first write error so renderers built from many
// Fprintf calls can report a truncated output instead of succeeding.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}
