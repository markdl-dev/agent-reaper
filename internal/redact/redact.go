// Package redact removes secrets from process command lines and free text
// before anything is rendered, stored or logged (constitution Principle VI).
package redact

import (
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
	envAssign = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=`)
	patterns  = []*regexp.Regexp{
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
	// Values consume shell escapes ("abc\ def", "a\"b") so no suffix survives.
	// Names start after whitespace or shell punctuation (|, ;, &, parentheses,
	// backticks, $( ), so "a|API_TOKEN=x" and "(--password x)" are covered.
	// optionName finds option names after whitespace or shell punctuation; the
	// value is read separately (see maskOptions) so names never overlap values.
	optionName  = regexp.MustCompile(`(^|[\s|;&()<>` + "`" + `])(--?[A-Za-z0-9][A-Za-z0-9_.\-]*)`)
	envInString = regexp.MustCompile(`(^|[^A-Za-z0-9_])([A-Za-z_][A-Za-z0-9_]*)=("(?:\\.|[^"\\])*"|'[^']*'|(?:\\.|[^\s"'&;|<>()])+)`)
)

// Argv returns a redacted, sanitised and size-bounded copy of argv.
func (r *Redactor) Argv(argv []string) []string {
	out := make([]string, 0, len(argv))
	maskNext := false
	for _, a := range argv {
		orig := a // raw: redaction must see real whitespace; String escapes control characters last
		switch {
		case maskNext:
			a = Mask // the value of a secret-named option fails closed, whatever it looks like
		case strings.HasPrefix(a, "-") && strings.Contains(a, "="):
			name, _, _ := strings.Cut(a, "=")
			if SecretName(name) {
				a = name + "=" + Mask
			}
		case strings.HasPrefix(a, "-"):
			// handled below via maskNext
		default:
			if m := envAssign.FindStringSubmatch(a); m != nil && SecretName(m[1]) {
				a = m[1] + "=" + Mask
			}
		}
		maskNext = strings.HasPrefix(orig, "-") && !strings.Contains(orig, "=") && SecretName(orig)
		out = append(out, r.String(a))
	}
	return truncate(out)
}

// String redacts secrets inside free text and shortens home-directory paths.
func (r *Redactor) String(s string) string {
	s = maskOptions(s)
	s = maskNamed(s, envInString, 2, 3)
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
		if end == len(s) || s[end] == '/' || !isPathChar(s[end]) {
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
