package redact

import (
	"strings"
	"testing"
)

const home = "/Users/alice"

func TestArgvSecretFlags(t *testing.T) {
	r := New(home)
	cases := []struct {
		in   []string
		want []string
	}{
		{[]string{"tool", "--token=abc123"}, []string{"tool", "--token=" + Mask}},
		{[]string{"tool", "--api-key", "abc123", "--verbose"}, []string{"tool", "--api-key", Mask, "--verbose"}},
		{[]string{"tool", "-password", "hunter2"}, []string{"tool", "-p" + Mask, Mask}}, // single-dash: flag letter only
		{[]string{"tool", "--client_secret=xyz"}, []string{"tool", "--client_secret=" + Mask}},
		{[]string{"tool", "--auth", "--next"}, []string{"tool", "--auth", Mask}},
		{[]string{"tool", "--password", "-hunter2"}, []string{"tool", "--password", Mask}},
		{[]string{"tool", "--password", "--token", "s3"}, []string{"tool", "--password", Mask}}, // adjacent masks merge
		{[]string{"env", "OPENAI_API_KEY=sk-live", "GITHUB_TOKEN=x", "PATH=/bin"}, []string{"env", Mask}},
		{[]string{"tool", "--port", "8080"}, []string{"tool", "--port", Mask}}, // structural: values are never shown
	}
	for _, c := range cases {
		got := r.Argv(c.in)
		if strings.Join(got, " ") != strings.Join(c.want, " ") {
			t.Errorf("Argv(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestStringTokenFormats(t *testing.T) {
	r := New(home)
	secrets := []string{
		"sk-ant-api03-AbCdEfGhIjKlMnOpQrStUvWx",
		"sk-proj-ABCDEFGHIJKLMNOPQRSTUV123",
		"ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123",
		"github_pat_11ABCDEFG0123456789_abcdefghijkl",
		"xoxb-1234567890-abcdefghij",
		"AKIAABCDEFGHIJKLMNOP",
		"AIzaSyA1234567890abcdefghijklmnopqrstu",
		"glpat-abcdefghij0123456789",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"Q2hhbmdlTWVQbGVhc2VUaGlzSXNBU2VjcmV0MTIzNDU2Nzg5",
	}
	for _, s := range secrets {
		out := r.String("value " + s + " end")
		if strings.Contains(out, s) {
			t.Errorf("secret %q not redacted: %q", s, out)
		}
		if !strings.Contains(out, Mask) {
			t.Errorf("mask missing for %q: %q", s, out)
		}
	}
}

func TestBearerAndURLs(t *testing.T) {
	r := New(home)
	// Realistic layouts: the header is its own argv element, or quoted inside a script.
	out := strings.Join(r.Argv([]string{"curl", "-H", "Authorization: Bearer abcdefghijklmnop", "https://user:pa55word@example.com/x?token=zzz&page=2"}), " ") +
		" | " + r.String(`sh -c "curl -H 'Authorization: Bearer abcdefghijklmnop' https://example.com/x?page=2"`)
	for _, bad := range []string{"abcdefghijklmnop", "pa55word", "user:", "token=zzz"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q leaked in %q", bad, out)
		}
	}
	if !strings.Contains(out, "page=2") || !strings.Contains(out, "example.com") {
		t.Errorf("over-redacted: %q", out)
	}
}

func TestHomePath(t *testing.T) {
	r := New(home)
	if got := r.String("/Users/alice/code/x and /Users/alicex/y"); got != "~/code/x and /Users/alicex/y" {
		t.Errorf("got %q", got)
	}
	if got := r.Path("/Users/alice"); got != "~" {
		t.Errorf("got %q", got)
	}
	if got := New("").String("/Users/alice/x"); got != "/Users/alice/x" {
		t.Errorf("empty home changed string: %q", got)
	}
}

func TestSanitizeAndTruncate(t *testing.T) {
	r := New(home)
	if got := r.String("a\nb\x00c\xff"); strings.ContainsAny(got, "\n\x00") || !strings.Contains(got, `\n`) {
		t.Errorf("not sanitized: %q", got)
	}
	long := []string{"tool"}
	for i := 0; i < 100; i++ {
		long = append(long, "--"+strings.Repeat("y", 100)) // option names are displayed
	}
	out := r.Argv(long)
	total := 0
	for _, a := range out {
		total += len(a) + 1
	}
	if total > MaxArgvBytes+len(TruncatedMarker)+1 {
		t.Errorf("not truncated: %d bytes", total)
	}
	if out[len(out)-1] != TruncatedMarker {
		t.Errorf("missing truncation marker: %q", out[len(out)-1])
	}
}

// The structural display keeps the program, paths, option names and known
// subcommands; every value is masked.
func TestNoFalsePositivesOnOrdinaryArgs(t *testing.T) {
	r := New(home)
	in := []string{"node", "/opt/app/server.js", "--port=3000", "--host", "127.0.0.1", "build", "short-hash-abc123"}
	want := []string{"node", Mask, "--port=" + Mask, "--host", Mask, "build", Mask}
	if got := r.Argv(in); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("structural display: %q, want %q", got, want)
	}
	if got := r.Argv([]string{"npx", "-y", "@modelcontextprotocol/server-memory", "mcp"}); strings.Join(got, " ") != "npx -y "+Mask+" mcp" {
		t.Errorf("package names are data; subcommands stay visible: %q", got)
	}
}

// R4: authorization values are redacted regardless of length.
func TestShortAuthorizationValues(t *testing.T) {
	r := New(home)
	for _, in := range []string{"Authorization: Basic dTpw", "authorization=abc", "Bearer x1", "Cookie: sid=a1", "x-api-key: k9"} {
		out := r.String(in)
		for _, v := range []string{"dTpw", "abc", "x1", "sid=a1", "k9"} {
			if strings.Contains(in, v) && strings.Contains(out, v) {
				t.Errorf("%q leaked in %q", v, out)
			}
		}
	}
	if got := r.String("Authorization: Basic dTpw"); got != "Authorization: "+Mask {
		t.Errorf("whole header value must be masked: %q", got)
	}
}

// Pass 2: secret options embedded inside a single argument are redacted.
func TestEmbeddedSecretOptions(t *testing.T) {
	r := New(home)
	cases := [][]string{
		{"npm exec pkg --password hunter2"},
		{"sh", "-c", "deploy --api-key abc123 && echo ok"},
		{"bash", "-c", "GITHUB_TOKEN=xyz789 make release"},
		{"node", "--token=t0k3n"},
	}
	for _, c := range cases {
		out := strings.Join(r.Argv(c), " ")
		for _, s := range []string{"hunter2", "abc123", "xyz789", "t0k3n"} {
			if strings.Contains(out, s) {
				t.Errorf("%q leaked in %q", s, out)
			}
		}
	}
	if got := strings.Join(r.Argv([]string{"sh", "-c", "run --verbose --port 80"}), " "); got != "sh -c "+Mask {
		t.Errorf("inline scripts are masked whole: %q", got)
	}
}

// Pass 3: quoted values in embedded free text are redacted (quotes included).
func TestQuotedEmbeddedValues(t *testing.T) {
	r := New(home)
	for _, in := range []string{`tool --password "hunter2" --x`, `tool --token='hunter2' ok`, `API_SECRET="hunter2" make`} {
		if got := r.String(in); strings.Contains(got, "hunter2") {
			t.Errorf("leak: %q", got)
		}
	}
	if got := r.String(`tool --label "not a secret" ok`); got != `tool --label "not a secret" ok` {
		t.Errorf("over-redacted: %q", got)
	}
	out := strings.Join(r.Argv([]string{"sh", "-c", `tool --password "hunter2"`}), " ")
	if strings.Contains(out, "hunter2") {
		t.Errorf("leak: %q", out)
	}
}

// Pass 4: embedded secret values starting with a dash are redacted.
func TestDashLeadingEmbeddedValue(t *testing.T) {
	if got := New(home).String("tool --password -hunter2 ok"); strings.Contains(got, "hunter2") {
		t.Errorf("leak: %q", got)
	}
}

// Pass 5: query keys use the full secret vocabulary.
func TestQuerySecretVocabulary(t *testing.T) {
	r := New(home)
	out := r.String("https://h/x?cookie=hunter2&credential=abc&page=2&private_key=k1")
	for _, s := range []string{"hunter2", "=abc", "k1"} {
		if strings.Contains(out, s) {
			t.Errorf("%q leaked: %q", s, out)
		}
	}
	if !strings.Contains(out, "page=2") {
		t.Errorf("over-redacted: %q", out)
	}
}

// Pass 6: every cookie in a Cookie/Set-Cookie header is redacted.
func TestMultiCookieHeader(t *testing.T) {
	out := New(home).String(`curl -H "Cookie: a=one; b=two; c=three" https://x`)
	for _, s := range []string{"one", "two", "three"} {
		if strings.Contains(out, "="+s) {
			t.Errorf("cookie %q leaked: %q", s, out)
		}
	}
	if !strings.Contains(out, "https://x") {
		t.Errorf("over-redacted: %q", out)
	}
}

// Pass 7: secrets separated by control whitespace are redacted before escaping.
func TestControlWhitespaceSeparatedSecret(t *testing.T) {
	r := New(home)
	for _, in := range []string{"deploy --password\thunter2", "deploy --password\nhunter2", "API_TOKEN=x1y2\tmake"} {
		out := strings.Join(r.Argv([]string{in}), " ")
		if strings.Contains(out, "hunter2") || strings.Contains(out, "x1y2") {
			t.Errorf("leak in %q -> %q", in, out)
		}
		if strings.ContainsAny(out, "\t\n") {
			t.Errorf("control characters not escaped: %q", out)
		}
	}
}

// Pass 9: any authorization scheme is fully redacted; argument count and
// separators count toward the bound.
func TestAuthorizationAnySchemeAndBounds(t *testing.T) {
	r := New(home)
	for _, in := range []string{"Authorization: Token hunter2", "authorization: AWS4-HMAC-SHA256 Credential=abc, Signature=def", "X-Api-Key: k9z"} {
		out := r.String(in)
		for _, s := range []string{"hunter2", "abc", "def", "k9z"} {
			if strings.Contains(in, s) && strings.Contains(out, s) {
				t.Errorf("%q leaked: %q", s, out)
			}
		}
	}
	many := make([]string, 100000)
	out := r.Argv(many)
	if len(out) > MaxArgs+1 || out[len(out)-1] != TruncatedMarker {
		t.Errorf("empty args not bounded: %d elements", len(out))
	}
	size := 0
	for _, a := range out {
		size += len(a) + 1
	}
	if size > MaxArgvBytes+len(TruncatedMarker)+1 {
		t.Errorf("rendered size %d exceeds bound", size)
	}
}

// Pass 11: shell-escaped and escaped-quote secret values are fully masked.
func TestShellEscapedSecretValues(t *testing.T) {
	r := New(home)
	for in, want := range map[string]string{
		`tool --password abc\ def --x`:  `tool --password ` + Mask + ` --x`,
		`tool --password "a\"bc def" z`: `tool --password "` + Mask + `" z`,
		`API_TOKEN=ab\ cd make`:         `API_TOKEN=` + Mask + ` make`,
		`tool --label a\ b`:             `tool --label a\ b`,
	} {
		if got := r.String(in); got != want {
			t.Errorf("String(%q) = %q, want %q", in, got, want)
		}
	}
}

// Pass 12: standard Base64 credentials containing '/' are redacted; paths are not.
func TestBase64WithSlash(t *testing.T) {
	r := New(home)
	for _, tok := range []string{"Abcdefghij1234567890/KLMNOPQRST098765432", "QmFzZTY0K2Jsb2I/xYz12345+AbCdEfGh0987654321=="} {
		if out := r.String("key " + tok + " end"); strings.Contains(out, tok) {
			t.Errorf("base64 leaked: %q", out)
		}
	}
	for _, path := range []string{"/opt/homebrew/lib/node_modules/@anthropic-ai/claude-code/cli.js", "~/Library/Caches/ms-playwright/chromium-1100/chrome-mac/Chromium.app", "node_modules/vite/bin/vite.js", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if out := r.String(path); out != path {
			t.Errorf("path over-redacted: %q -> %q", path, out)
		}
	}
}

// Pass 14: secret options are masked even in argv[0].
func TestArgvZeroSecretOption(t *testing.T) {
	out := strings.Join(New(home).Argv([]string{"--api-key", "hunter2"}), " ")
	if strings.Contains(out, "hunter2") {
		t.Errorf("leak: %q", out)
	}
	if got := strings.Join(New(home).Argv([]string{"--token=abc"}), " "); strings.Contains(got, "abc") {
		t.Errorf("leak: %q", got)
	}
}

// Pass 16: assignments and options after shell punctuation are redacted.
func TestShellSeparatorBoundaries(t *testing.T) {
	r := New(home)
	for _, in := range []string{"producer|API_TOKEN=hunter2 consumer", "a||API_TOKEN=hunter2 b", "x;SECRET_KEY=hunter2 y", "(DB_PASSWORD=hunter2 run)", "a&&tool --password hunter2"} {
		if out := strings.Join(r.Argv([]string{"sh", "-c", in}), " "); strings.Contains(out, "hunter2") {
			t.Errorf("leak in %q: %q", in, out)
		}
	}
}

// Pass 17: a secret flag following a non-secret flag is still redacted.
func TestSecretFlagAfterNonSecretFlag(t *testing.T) {
	r := New(home)
	for _, in := range []string{"tool --verbose --token hunter2", "tool -v --password=hunter2", "a --x --y --api-key 'hunter2' z", "tool --token --verbose hunter2"} {
		out := r.String(in)
		if strings.Contains(out, "hunter2") && !strings.HasSuffix(in, "--verbose hunter2") {
			t.Errorf("leak in %q: %q", in, out)
		}
	}
	if got := r.String("tool --verbose --port 80"); got != "tool --verbose --port 80" {
		t.Errorf("over-redacted: %q", got)
	}
}

// Pass 18: quoted option tokens and ANSI-C quoted assignments in free text;
// argv display is structural, so no argv value can leak.
func TestQuotedOptionTokenAndANSICAssignment(t *testing.T) {
	r := New(home)
	for _, in := range []string{`tool '--password=hunter2'`, `API_TOKEN=$'hunter2' make`, `a "--token" hunter2`, `X_SECRET=ab'hunter2'cd y`} {
		if got := r.String(in); strings.Contains(got, "hunter2") {
			t.Errorf("free text leak in %q: %q", in, got)
		}
	}
	tricky := [][]string{
		{"sh", "-c", `tool '--password=hunter2'`},
		{"tool", "--pw", "hunter2"},
		{"mysql", "-p", "hunter2"},
		{"tool", "hunter2"},
		{"curl", "https://user:hunter2@host/x"},
		{"npm exec pkg --password=hunter2"},
	}
	for _, argv := range tricky {
		if out := strings.Join(r.Argv(argv), " "); strings.Contains(out, "hunter2") {
			t.Errorf("argv leak for %q: %q", argv, out)
		}
	}
}

// Pass 20: attached short-option values are masked.
func TestAttachedShortOptionValue(t *testing.T) {
	r := New(home)
	for _, argv := range [][]string{{"mysql", "-psk-proj-ABCDEFGHIJKLMNOPQRSTUV123"}, {"mysql", "-phunter2"}, {"tool", "-password", "hunter2"}} {
		out := strings.Join(r.Argv(argv), " ")
		if strings.Contains(out, "hunter2") || strings.Contains(out, "sk-proj") {
			t.Errorf("leak for %q: %q", argv, out)
		}
	}
	if got := strings.Join(r.Argv([]string{"ls", "-l", "-a"}), " "); got != "ls -l -a" {
		t.Errorf("plain short flags changed: %q", got)
	}
}

// Pass 22: an argv[0] that does not name the executable is masked.
func TestUnverifiedArgv0(t *testing.T) {
	r := New(home)
	if out := strings.Join(r.ArgvFor("/usr/bin/sleep", []string{"hunter2", "100"}), " "); strings.Contains(out, "hunter2") {
		t.Errorf("custom argv[0] leaked: %q", out)
	}
	if out := strings.Join(r.ArgvFor("/opt/homebrew/bin/node", []string{"node", "/w/app.js"}), " "); out != "node "+Mask {
		t.Errorf("verified basename argv[0] should show: %q", out)
	}
	if out := strings.Join(r.ArgvFor("/opt/homebrew/bin/node", []string{"npm exec @x/mcp-server --token t"}), " "); strings.Contains(out, " t") || out != "npm exec "+Mask+" --token "+Mask {
		t.Errorf("title rendering: %q", out)
	}
}

// Pass 24: the home prefix is shortened only at a path boundary.
func TestHomeLeadingBoundary(t *testing.T) {
	r := New(home)
	for in, want := range map[string]string{
		"/backup/Users/alice/project": "/backup/Users/alice/project",
		"x=/Users/alice/p":            "x=~/p",
		"/Users/alice":                "~",
		"http://h/Users/alice/x":      "http://h/Users/alice/x",
	} {
		if got := r.Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
}

// Pass 25: path-like aliases never count as the executable's basename.
func TestArgv0PathAlias(t *testing.T) {
	r := New(home)
	for _, argv := range [][]string{{"hunter2/node", "/w/app.js"}, {"/tmp/hunter2/node"}, {"hunter2"}} {
		if out := strings.Join(r.ArgvFor("/usr/bin/node", argv), " "); strings.Contains(out, "hunter2") {
			t.Errorf("alias leaked: %q -> %q", argv, out)
		}
	}
	if out := strings.Join(r.ArgvFor("/usr/bin/node", []string{"/usr/bin/node", "/w/app.js"}), " "); out != "/usr/bin/node "+Mask {
		t.Errorf("exact path should show: %q", out)
	}
}

// Pass 26: untrusted title tokens and positional paths are never displayed;
// a verified argv[0] with spaces stays one token.
func TestTitlePathsMaskedAndTrustedArgv0WithSpaces(t *testing.T) {
	r := New(home)
	if out := strings.Join(r.ArgvFor("/usr/bin/node", []string{"hunter2/node worker"}), " "); strings.Contains(out, "hunter2") {
		t.Errorf("title path leaked: %q", out)
	}
	if out := strings.Join(r.ArgvFor("/usr/bin/tool", []string{"tool", "/tmp/hunter2/x", "@hunter2/pkg"}), " "); strings.Contains(out, "hunter2") {
		t.Errorf("positional path/package leaked: %q", out)
	}
	exe := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	got := r.ArgvFor(exe, []string{exe, "--headless"})
	if len(got) != 2 || got[0] != exe || got[1] != "--headless" {
		t.Errorf("trusted argv[0] with spaces: %q", got)
	}
}

// Pass 27: an untrusted argv[0] is masked even when dash-prefixed.
func TestDashPrefixedUntrustedArgv0(t *testing.T) {
	if out := strings.Join(New(home).ArgvFor("/usr/bin/x", []string{"--hunter2", "--v"}), " "); strings.Contains(out, "hunter2") {
		t.Errorf("leak: %q", out)
	}
}
