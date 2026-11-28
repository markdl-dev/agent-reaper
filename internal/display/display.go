// Package display holds the shared output sanitizers used by every renderer
// and by persisted plans: paths are shortened and secrets redacted (spec
// F01 FR-022, FR-023; F02 FR-043). It never reads account databases.
package display

import (
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/redact"
)

// Path redacts secret-shaped segments and shortens home-directory paths.
func Path(p string) string {
	home, _ := os.UserHomeDir()
	return redact.New(home).String(p)
}

// Name is an executable's redacted basename.
func Name(exe string) string { return Path(path.Base(exe)) }

// Evidence returns redacted copies of evidence items.
func Evidence(in []classify.Evidence) []classify.Evidence {
	out := make([]classify.Evidence, len(in))
	for i, e := range in {
		e.Fact, e.Source = Path(e.Fact), Path(e.Source)
		out[i] = e
	}
	return out
}

// Protection returns a redacted copy of a protection (nil stays nil).
func Protection(in *classify.Protection) *classify.Protection {
	if in == nil {
		return nil
	}
	p := *in
	p.Source, p.Rule = Path(p.Source), Path(p.Rule)
	return &p
}

// Overrides returns display copies of policy overrides (operator text may
// contain paths, secrets or control characters).
func Overrides(in []policy.Override) []policy.Override {
	out := make([]policy.Override, len(in))
	for i, o := range in {
		out[i] = policy.Override{Name: Path(o.Name), UnprotectClass: Path(o.UnprotectClass), Reason: Path(o.Reason)}
	}
	return out
}

// UserName never consults account databases (NSS may reach LDAP/NIS/SSSD over
// the network): the invoking user's name comes from the environment, every
// other owner is shown as a numeric uid.
func UserName(uid int) string {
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
