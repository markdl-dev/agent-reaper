// Package report renders classification results as tables or versioned JSON.
// All process data reaching this package is already redacted.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/redact"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// SchemaVersion of the JSON document (contracts/scan-output.schema.json).
const SchemaVersion = 1

// Filter selects which items are rendered.
type Filter struct {
	All      bool
	Verdicts []string
}

func (f Filter) include(it *classify.Item) bool {
	if len(f.Verdicts) > 0 {
		return slices.Contains(f.Verdicts, it.Verdict)
	}
	if f.All {
		return true
	}
	// Default view: agent-related processes, plus agent-reaper itself. Other
	// users' unrecognised processes are protected but only shown with --all or
	// an explicit --verdict filter.
	return it.AgentRelated || it.Verdict == taxonomy.VerdictUnknown ||
		(it.Protection != nil && it.Protection.Class == taxonomy.ClassSelf)
}

// ProcessJSON is one process in the JSON document.
type ProcessJSON struct {
	PID          int                  `json:"pid"`
	PPID         int                  `json:"ppid"`
	PGID         int                  `json:"pgid"`
	StartTime    time.Time            `json:"start_time"`
	UID          int                  `json:"uid"`
	User         string               `json:"user"`
	Executable   string               `json:"executable"`
	Argv         []string             `json:"argv"`
	TTY          bool                 `json:"tty"`
	State        string               `json:"state"`
	RSSKiB       *int64               `json:"rss_kib"`
	CPUPercent   *float64             `json:"cpu_percent"`
	AgeSeconds   int64                `json:"age_seconds"`
	Harness      string               `json:"harness"`
	Role         string               `json:"role"`
	Rule         string               `json:"recognition_rule,omitempty"`
	Lineage      string               `json:"lineage"`
	Activity     string               `json:"activity"`
	ServiceLabel *string              `json:"service_label"`
	Verdict      string               `json:"verdict"`
	Reason       string               `json:"reason"`
	Protection   *classify.Protection `json:"protection"`
	TreeRoot     *int                 `json:"tree_root"`
	Evidence     []classify.Evidence  `json:"evidence"`
	Missing      []classify.Evidence  `json:"missing"`
}

// Document is the scan JSON document.
type Document struct {
	SchemaVersion int       `json:"schema_version"`
	GeneratedAt   time.Time `json:"-"`
	HostPlatform  string    `json:"host_platform"`
	Sampling      struct {
		WindowMS  int64  `json:"window_ms"`
		Available bool   `json:"available"`
		Error     string `json:"error,omitempty"`
	} `json:"sampling"`
	Policy struct {
		Source    string            `json:"source"`
		Overrides []policy.Override `json:"overrides"`
	} `json:"policy"`
	Processes []ProcessJSON  `json:"processes"`
	Summary   map[string]int `json:"summary"`
}

// MarshalJSON keeps generated_at in RFC 3339.
func (d Document) MarshalJSON() ([]byte, error) {
	type alias Document
	return json.Marshal(struct {
		alias
		GeneratedAt string `json:"generated_at"`
	}{alias(d), d.GeneratedAt.UTC().Format(time.RFC3339)})
}

// userName never consults account databases (NSS may reach LDAP/NIS/SSSD over
// the network): the invoking user's name comes from the environment, every
// other owner is shown as a numeric uid.
func userName(uid int) string {
	if uid == os.Getuid() {
		for _, k := range []string{"USER", "LOGNAME"} {
			// Caller-controlled: use it only if the redactor leaves it unchanged
			// (no secret shapes, control bytes or separators).
			if n := os.Getenv(k); n != "" && !strings.ContainsAny(n, " /\t\n") && redact.New("").String(n) == n {
				return n
			}
		}
	}
	return "uid:" + strconv.Itoa(uid)
}

// ToProcessJSON converts one item.
func ToProcessJSON(r *classify.Result, it *classify.Item) ProcessJSON {
	p := it.Process
	pj := ProcessJSON{
		PID: p.PID, PPID: p.PPID, PGID: p.PGID, StartTime: p.StartTime.UTC(), UID: p.UID,
		User: userName(p.UID), Executable: displayPath(p.Executable), Argv: p.Argv, TTY: p.HasTTY, State: string(p.State),
		RSSKiB: p.RSSKiB, CPUPercent: p.CPUPercent,
		AgeSeconds: int64(r.Snapshot.Taken.Sub(p.StartTime) / time.Second),
		Harness:    string(it.Harness), Role: string(it.Role), Rule: displayPath(it.Rule), Lineage: it.Lineage,
		Activity: it.Activity, Verdict: it.Verdict, Reason: displayPath(it.Reason),
	}
	pj.Protection, pj.Evidence, pj.Missing = sanitized(it)
	if pj.Argv == nil {
		pj.Argv = []string{}
	}
	if pj.Evidence == nil {
		pj.Evidence = []classify.Evidence{}
	}
	if pj.Missing == nil {
		pj.Missing = []classify.Evidence{}
	}
	if p.ServiceLabel != "" {
		l := displayPath(p.ServiceLabel)
		pj.ServiceLabel = &l
	}
	if it.TreeRoot != 0 {
		tr := it.TreeRoot
		pj.TreeRoot = &tr
	}
	return pj
}

func sorted(r *classify.Result, f Filter) []*classify.Item {
	var items []*classify.Item
	for _, it := range r.Items {
		if f.include(it) {
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		ri, rj := rank(items[i].Verdict), rank(items[j].Verdict)
		if ri != rj {
			return ri < rj
		}
		return items[i].Process.PID < items[j].Process.PID
	})
	return items
}

func rank(v string) int {
	switch v {
	case taxonomy.VerdictOrphanCandidate:
		return 0
	case taxonomy.VerdictUnknown:
		return 1
	case taxonomy.VerdictInUse:
		return 2
	case taxonomy.VerdictProtected:
		return 3
	}
	return 4
}

// Summary counts every classified process by verdict.
func Summary(r *classify.Result) map[string]int {
	s := map[string]int{}
	for _, v := range taxonomy.AllVerdicts {
		s[v] = 0
	}
	for _, it := range r.Items {
		s[it.Verdict]++
	}
	return s
}

// BuildDocument builds the JSON document.
func BuildDocument(r *classify.Result, f Filter) Document {
	var d Document
	d.SchemaVersion = SchemaVersion
	d.GeneratedAt = r.Snapshot.Taken
	d.HostPlatform = r.Snapshot.Platform
	d.Sampling.WindowMS = r.Snapshot.SamplingWindow.Milliseconds()
	d.Sampling.Available = r.Snapshot.SamplingAvailable
	d.Sampling.Error = r.Snapshot.SamplingError
	d.Policy.Source = displayPath(r.Policy.Source)
	d.Policy.Overrides = SanitizedOverrides(r.Policy.Overrides)
	d.Processes = []ProcessJSON{}
	for _, it := range sorted(r, f) {
		d.Processes = append(d.Processes, ToProcessJSON(r, it))
	}
	d.Summary = Summary(r)
	return d
}

// WriteJSON writes the scan document.
func WriteJSON(w io.Writer, r *classify.Result, f Filter) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(BuildDocument(r, f))
}

// SanitizedOverrides returns display copies of policy overrides (operator text
// may contain paths, secrets or control characters).
func SanitizedOverrides(in []policy.Override) []policy.Override {
	out := make([]policy.Override, len(in))
	for i, o := range in {
		out[i] = policy.Override{Name: displayPath(o.Name), UnprotectClass: displayPath(o.UnprotectClass), Reason: displayPath(o.Reason)}
	}
	return out
}

// OverrideBanner returns the visible notice for active overrides, or "".
func OverrideBanner(pol *policy.Policy) string {
	if len(pol.Overrides) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("WARNING: built-in protections disabled by policy overrides:\n")
	for _, o := range SanitizedOverrides(pol.Overrides) {
		fmt.Fprintf(&b, "  - %s removes %q: %s\n", o.Name, o.UnprotectClass, o.Reason)
	}
	return b.String()
}

func fmtRSS(v *int64) string {
	if v == nil {
		return "?"
	}
	kib := *v
	switch {
	case kib >= 1<<20:
		return fmt.Sprintf("%.1fG", float64(kib)/(1<<20))
	case kib >= 1<<10:
		return fmt.Sprintf("%.0fM", float64(kib)/(1<<10))
	}
	return fmt.Sprintf("%dK", kib)
}

func fmtAge(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// WriteTable writes the human-readable scan.
func WriteTable(w io.Writer, r *classify.Result, f Filter) error {
	ew := &errWriter{w: w}
	w = ew
	if b := OverrideBanner(r.Policy); b != "" {
		fmt.Fprint(w, b+"\n")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PID\tNAME\tHARNESS\tROLE\tOWNER\tLINEAGE\tACTIVITY\tRSS\tAGE\tVERDICT\tREASON")
	for _, it := range sorted(r, f) {
		p := it.Process
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.PID, trunc(displayPath(path.Base(p.Executable)), 24),
			it.Harness, it.Role, userName(p.UID), it.Lineage, it.Activity, fmtRSS(p.RSSKiB),
			fmtAge(r.Snapshot.Taken.Sub(p.StartTime)), it.Verdict, trunc(displayPath(it.Reason), 70))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	s := Summary(r)
	fmt.Fprintf(w, "\n%d orphan-candidate, %d unknown, %d in-use, %d protected, %d not-agent (hidden unless --all)\n",
		s[taxonomy.VerdictOrphanCandidate], s[taxonomy.VerdictUnknown], s[taxonomy.VerdictInUse],
		s[taxonomy.VerdictProtected], s[taxonomy.VerdictNotAgent])
	fmt.Fprintf(w, "policy: %s; sampling: %s", displayPath(r.Policy.Source), samplingNote(r))
	fmt.Fprintln(w, "\nread-only: no process was signalled and no file was changed.")
	return ew.err
}

// sanitized returns output copies of an item's protection and evidence with
// paths shortened and secrets redacted (operator rule sources and reasons can
// contain home-directory paths).
func sanitized(it *classify.Item) (*classify.Protection, []classify.Evidence, []classify.Evidence) {
	var prot *classify.Protection
	if it.Protection != nil {
		p := *it.Protection
		p.Source, p.Rule = displayPath(p.Source), displayPath(p.Rule)
		prot = &p
	}
	clean := func(in []classify.Evidence) []classify.Evidence {
		out := make([]classify.Evidence, len(in))
		for i, e := range in {
			e.Fact, e.Source = displayPath(e.Fact), displayPath(e.Source)
			out[i] = e
		}
		return out
	}
	return prot, clean(it.Evidence), clean(it.Missing)
}

// displayPath redacts secret-shaped segments and shortens home-directory
// paths (spec FR-022, FR-023).
func displayPath(p string) string {
	home, _ := os.UserHomeDir()
	return redact.New(home).String(p)
}

func samplingNote(r *classify.Result) string {
	if r.Snapshot.SamplingAvailable {
		return r.Snapshot.SamplingWindow.String()
	}
	return "unavailable (" + r.Snapshot.SamplingError + ")"
}

func trunc(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
