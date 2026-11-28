// Package redact removes secrets from process command lines and free text
// before anything is rendered, stored or logged (constitution Principle VI).
package redact

import (
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Mask replaces every redacted value.
const Mask = "[REDACTED]"

// MaxArgvBytes bounds the total size of a rendered argument list, counting one
// separator per argument; MaxArgs bounds the number of arguments.
const (
	MaxArgvBytes = 4096
	MaxArgs      = 256
)

// TruncatedMarker is appended when an argument list is truncated.
const TruncatedMarker = "…[truncated]"

// Redactor redacts secrets and shortens home-directory paths.
type Redactor struct {
	home string
}

// New returns a Redactor; home may be empty to disable path shortening.
func New(home string) *Redactor {
	return &Redactor{home: strings.TrimRight(home, "/")}
}

var secretWords = []string{
	"token", "secret", "passw", "pwd", "apikey", "api_key", "api-key", "credential",
	"cookie", "bearer", "jwt", "privatekey", "private_key", "private-key", "dsn",
}

var secretParts = map[string]bool{
	"key": true, "auth": true, "authorization": true, "session": true, "sessionid": true,
	"pass": true, "sig": true, "signature": true, "private": true,
}

// SecretName reports whether an option or variable name suggests a secret value.
func SecretName(name string) bool {
	n := strings.ToLower(strings.TrimLeft(name, "-"))
	if n == "" {
		return false
	}
	for _, w := range secretWords {
		if strings.Contains(n, w) {
			return true
		}
	}
	for _, p := range strings.FieldsFunc(n, func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		if secretParts[p] {
			return true
		}
	}
	return false
}

var (
	patterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{16,}`),
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`xox[abprs]-[A-Za-z0-9\-]{10,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`AIza[0-9A-Za-z_\-]{30,}`),
		regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{20,}`),
		regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`),
	}
	schemeValue = regexp.MustCompile(`(?i)\b(bearer|basic|digest|negotiate)\s+[^\s"',;]+`)
	authHeader  = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|x-api-key|api-key)(\s*[:=]\s*)[^"'\n]+`)
	cookieHdr   = regexp.MustCompile(`(?i)\b((?:set-)?cookie)(\s*:\s*)[^"'\n]+`)
	urlUserinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)[^/@\s]+@`)
	queryParam  = regexp.MustCompile(`([?&;])([A-Za-z0-9_.\-]+)=([^&;\s#"']+)`)
	highEntropy = regexp.MustCompile(`[A-Za-z0-9_\-+=]{32,}`)
	// Standard-alphabet Base64 may contain '/'; it has no '.', '_' or '-', which
	// keeps ordinary paths (and absolute/home paths, excluded below) intact.
	base64Slash = regexp.MustCompile(`(^|[^A-Za-z0-9+/=._~\-])([A-Za-z0-9+][A-Za-z0-9+/]{30,}[A-Za-z0-9+/=]={0,2})`)
	// Free-text option and assignment names start after whitespace, quotes or
	// shell punctuation; values are read with shell-token rules (shellTokenEnd)
	// so names never overlap values and no quoted/escaped suffix survives.
	optionName = regexp.MustCompile(`(^|[\s|;&()<>'"` + "`" + `])(--?[A-Za-z0-9][A-Za-z0-9_.\-]*)`)
	envName    = regexp.MustCompile(`(^|[^A-Za-z0-9_])([A-Za-z_][A-Za-z0-9_]*)=`)
)

// structuralWords are subcommands shown verbatim in argument displays; they
// are never secrets.
var structuralWords = map[string]bool{
	"exec": true, "run": true, "dlx": true, "x": true, "gateway": true, "serve": true, "server": true,
	"s": true, "dev": true, "start": true, "preview": true, "build": true, "mcp": true, "mcp-server": true,
	"app-server": true, "stdio": true, "sse": true, "http": true, "daemon": true, "tunnel": true,
	"agent": true, "resume": true, "chat": true, "watch": true, "test": true, "status": true,
	"attach": true, "new": true, "help": true, "version": true, "list": true, "--": true,
	// launcher and interpreter names that appear as process-title words
	"npm": true, "npx": true, "pnpm": true, "pnpx": true, "yarn": true, "bunx": true, "bun": true,
	"uvx": true, "pipx": true, "node": true, "python": true, "python3": true, "deno": true,
}

var (
	optionNameRe = regexp.MustCompile(`^--?[A-Za-z0-9][A-Za-z0-9_.\-]*$`)
	scopedPkgRe  = regexp.MustCompile(`^@[A-Za-z0-9._\-]+/[A-Za-z0-9._\-]+(@[A-Za-z0-9._\-]+)?$`)
)

// Argv returns a fail-closed structural display of a command line: the
// executable, option names, path-like tokens and known subcommands are shown;
// every other value (option values, positional arguments, inline scripts) is
// replaced by Mask. Secret detection is therefore not needed for argv values.
func (r *Redactor) Argv(argv []string) []string { return r.argv(argv, true) }

// ArgvFor renders an argument vector observed for executable exe. argv[0] is
// process-controlled (e.g. `exec -a`), so it is shown as the program only when
// it names exe (same path or basename); otherwise it is treated like any other
// value. Collectors must use ArgvFor.
func (r *Redactor) ArgvFor(exe string, argv []string) []string {
	trusted := len(argv) > 0 && exe != "" &&
		(argv[0] == exe || (!strings.Contains(argv[0], "/") && argv[0] == path.Base(exe)))
	return r.argv(argv, trusted)
}

func (r *Redactor) argv(argv []string, argv0Trusted bool) []string {
	out := make([]string, 0, len(argv))
	maskNext := false
	for i, a := range argv {
		if i == 0 && argv0Trusted && !strings.HasPrefix(a, "-") && !strings.ContainsAny(a, " \t\n\r") {
			out = append(out, r.String(a)) // the verified program path
			continue
		}
		toks := []string{a}
		if i == 0 && strings.ContainsAny(a, " \t\n\r") {
			toks = strings.Fields(a) // a rewritten process title: every word is a token
		} else if i == 0 && !argv0Trusted && !strings.HasPrefix(a, "-") {
			out = append(out, Mask) // an unverified program name is arbitrary text
			continue
		}
		for _, t := range toks {
			disp, secretFlag := r.structuralToken(t, maskNext)
			out = append(out, disp)
			maskNext = secretFlag
		}
	}
	return truncate(collapseMasks(out))
}

// structuralToken returns the display form of one argument and whether it is
// a secret-named option whose next token is its value.
func (r *Redactor) structuralToken(a string, valueOfSecret bool) (string, bool) {
	switch {
	case valueOfSecret:
		return Mask, false
	case a == "":
		return a, false
	case structuralWords[a]:
		return a, false
	case strings.ContainsAny(a, " \t\n\r"):
		return Mask, false // inline scripts and titles embedded as values
	case strings.HasPrefix(a, "-") && a != "-":
		name, _, hasValue := strings.Cut(a, "=")
		if !optionNameRe.MatchString(name) {
			return Mask, false
		}
		if hasValue {
			return r.String(name) + "=" + Mask, false
		}
		if !strings.HasPrefix(name, "--") && len(name) > 2 {
			// "-pVALUE": a short option may carry its value attached; show only
			// the flag letter (secret-flag chaining still uses the full token).
			return name[:2] + Mask, SecretName(name)
		}
		return r.String(name), SecretName(name)
	case strings.Contains(a, "://") || strings.ContainsAny(a, "=:"):
		return Mask, false // URLs, assignments, host:port/user:pass forms
	case scopedPkgRe.MatchString(a):
		return r.String(a), false
	case strings.Contains(a, "/"):
		return r.String(a), false // paths: shown with secret-shape redaction
	}
	return Mask, false
}

// collapseMasks merges consecutive masked tokens.
func collapseMasks(in []string) []string {
	out := in[:0:0]
	for _, t := range in {
		if t == Mask && len(out) > 0 && out[len(out)-1] == Mask {
			continue
		}
		out = append(out, t)
	}
	return out
}

// String redacts secrets inside free text and shortens home-directory paths.
func (r *Redactor) String(s string) string {
	s = maskOptions(s)
	s = maskAssignments(s)
	s = urlUserinfo.ReplaceAllString(s, "${1}"+Mask+"@")
	s = maskNamed(s, queryParam, 2, 3)                  // same vocabulary as option names (SecretName)
	s = authHeader.ReplaceAllString(s, "${1}${2}"+Mask) // the whole header value, any scheme
	s = cookieHdr.ReplaceAllString(s, "${1}${2}"+Mask)  // every cookie in the header value
	s = schemeValue.ReplaceAllString(s, "${1} "+Mask)   // bare "Bearer x" outside a header
	for _, p := range patterns {
		s = p.ReplaceAllString(s, Mask)
	}
	s = maskBase64Slash(s)
	s = highEntropy.ReplaceAllStringFunc(s, func(tok string) string {
		if tok == Mask || !hasLetterAndDigit(tok) {
			return tok
		}
		return Mask
	})
	return r.Path(sanitize(s))
}

// maskAssignments masks NAME=value where NAME is secret-named; the value is the
// whole shell token (quotes, $'...', escapes and adjacent fragments included).
func maskAssignments(s string) string {
	idx := envName.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		ns, ne, vs := m[4], m[5], m[1]
		if vs < last || !SecretName(s[ns:ne]) {
			continue
		}
		ve := shellTokenEnd(s, vs)
		if ve == vs || s[vs:ve] == Mask {
			continue
		}
		b.WriteString(s[last:vs])
		b.WriteString(Mask)
		last = ve
	}
	b.WriteString(s[last:])
	return b.String()
}

// maskOptions masks the value of every secret-named option embedded in free
// text: "--name=value" masks value; "--name value" masks the next shell token
// whatever it looks like (fail closed, matching Argv).
func maskOptions(s string) string {
	idx := optionName.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	type span struct{ start, end int }
	var spans []span
	for _, m := range idx {
		ns, ne := m[4], m[5]
		if !SecretName(s[ns:ne]) {
			continue
		}
		vs := ne
		if vs < len(s) && (s[vs] == '"' || s[vs] == '\'') {
			vs++ // a quoted option name: "--token" value
		}
		if vs < len(s) && s[vs] == '=' {
			vs++
		} else {
			for vs < len(s) && (s[vs] == ' ' || s[vs] == '\t' || s[vs] == '\n' || s[vs] == '\r') {
				vs++
			}
			if vs == ne { // no separator: the name is just a prefix of something else
				continue
			}
		}
		ve := shellTokenEnd(s, vs)
		if ve > vs {
			spans = append(spans, span{vs, ve})
		}
	}
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		if sp.start < last {
			continue
		}
		b.WriteString(s[last:sp.start])
		val := s[sp.start:sp.end]
		if n := len(val); n >= 2 && (val[0] == '"' || val[0] == '\'') && val[n-1] == val[0] {
			b.WriteByte(val[0])
			b.WriteString(Mask)
			b.WriteByte(val[0])
		} else {
			b.WriteString(Mask)
		}
		last = sp.end
	}
	b.WriteString(s[last:])
	return b.String()
}

// shellTokenEnd returns the end of the shell token starting at i, honouring
// single/double quotes and backslash escapes; unquoted whitespace and shell
// metacharacters end the token.
func shellTokenEnd(s string, i int) int {
	for i < len(s) {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s):
			i += 2
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return len(s)
			}
			i += j + 2
		case c == '"':
			k := i + 1
			for k < len(s) && s[k] != '"' {
				if s[k] == '\\' {
					k++
				}
				k++
			}
			if k >= len(s) {
				return len(s)
			}
			i = k + 1
		case strings.IndexByte(" \t\n\r&;|<>()", c) >= 0:
			return i
		default:
			i++
		}
	}
	return i
}

// maskBase64Slash masks Base64 tokens containing '/' or '+' that have upper
// and lower case letters and digits.
func maskBase64Slash(s string) string {
	idx := base64Slash.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		ts, te := m[4], m[5]
		tok := s[ts:te]
		if !strings.ContainsAny(tok, "/+") || !mixedCaseDigits(tok) {
			continue
		}
		b.WriteString(s[last:ts])
		b.WriteString(Mask)
		last = te
	}
	b.WriteString(s[last:])
	return b.String()
}

func mixedCaseDigits(s string) bool {
	var lo, up, dg bool
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z':
			lo = true
		case c >= 'A' && c <= 'Z':
			up = true
		case c >= '0' && c <= '9':
			dg = true
		}
	}
	return lo && up && dg
}

// maskNamed masks the value group of every match whose name group is a
// secret name, e.g. "--password hunter2" or "API_TOKEN=x" embedded in one
// argument such as a process title or `sh -c` script.
func maskNamed(s string, re *regexp.Regexp, nameGroup, valueGroup int) string {
	idx := re.FindAllStringSubmatchIndex(s, -1)
	if idx == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range idx {
		name := s[m[2*nameGroup]:m[2*nameGroup+1]]
		vs, ve := m[2*valueGroup], m[2*valueGroup+1]
		val := s[vs:ve]
		if !SecretName(name) || val == Mask {
			continue
		}
		b.WriteString(s[last:vs])
		if n := len(val); n >= 2 && (val[0] == '"' || val[0] == '\'') && val[n-1] == val[0] {
			b.WriteByte(val[0]) // keep the quoting delimiters
			b.WriteString(Mask)
			b.WriteByte(val[0])
		} else {
			b.WriteString(Mask)
		}
		last = ve
	}
	b.WriteString(s[last:])
	return b.String()
}

// Path replaces occurrences of the home directory with "~".
func (r *Redactor) Path(s string) string {
	if r.home == "" || r.home == "/" {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, r.home)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		end := i + len(r.home)
		leading := i == 0 || (!isPathChar(s[i-1]) && s[i-1] != '/' && s[i-1] != '~')
		if leading && (end == len(s) || s[end] == '/' || !isPathChar(s[end])) {
			b.WriteString(s[:i])
			b.WriteString("~")
		} else {
			b.WriteString(s[:end])
		}
		s = s[end:]
	}
}

func isPathChar(c byte) bool {
	return c == '-' || c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func hasLetterAndDigit(s string) bool {
	var l, d bool
	for _, c := range s {
		switch {
		case c >= '0' && c <= '9':
			d = true
		case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
			l = true
		}
	}
	return l && d
}

func sanitize(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return s
	}
	var b strings.Builder
	for _, c := range s {
		switch {
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '\r':
			b.WriteString(`\r`)
		case c < 0x20 || c == 0x7f:
			b.WriteString(`\x`)
			b.WriteString(hex2(byte(c)))
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

func hex2(c byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[c>>4], digits[c&0xf]})
}

func truncate(argv []string) []string {
	total := 0
	for i, a := range argv {
		if i >= MaxArgs || total+len(a)+1 > MaxArgvBytes {
			out := append([]string{}, argv[:i]...)
			if rest := MaxArgvBytes - total - 1; i < MaxArgs && rest > 0 {
				cut := a[:min(rest, len(a))]
				for !utf8.ValidString(cut) && len(cut) > 0 {
					cut = cut[:len(cut)-1]
				}
				out = append(out, cut)
			}
			return append(out, TruncatedMarker)
		}
		total += len(a) + 1
	}
	return argv
}
