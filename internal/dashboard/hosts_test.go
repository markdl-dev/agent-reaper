package dashboard

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

// T005 — allowed hosts and --allow-host validation (data-model AllowedHosts).
func TestValidateAllowHost(t *testing.T) {
	good := map[string]string{
		"box.example.ts.net":  "box.example.ts.net",
		"BOX.Example.TS.net":  "box.example.ts.net",
		"a-b.c":               "a-b.c",
		"x1.tailnet-0.ts.net": "x1.tailnet-0.ts.net",
	}
	for in, want := range good {
		got, err := ValidateAllowHost(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	long := strings.Repeat(strings.Repeat("a", 60)+".", 4) + strings.Repeat("e", 10) + ".ts.net" // 257 bytes
	bad := []string{
		"", "localhost", "*.ts.net", "box.*.net", "100.101.102.103", "::1", "[::1]", "fd7a::1",
		"box.example.ts.net:443", "-box.ts.net", "box-.ts.net", "box..ts.net", ".box.ts.net",
		"box.ts.net.", "box_1.ts.net", "bóx.ts.net", "box ts.net", "http://box.ts.net",
		strings.Repeat("a", 64) + ".ts.net", long,
	}
	for _, in := range bad {
		if got, err := ValidateAllowHost(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		} else {
			var ue *UsageError
			if !errors.As(err, &ue) {
				t.Errorf("%q: want a usage error, got %T", in, err)
			}
		}
	}
}

func TestAllowedHosts(t *testing.T) {
	v4 := ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback}
	v6 := ListenAddress{IP: netip.MustParseAddr("::1"), Port: 9000, Kind: KindLoopback}
	tn := ListenAddress{IP: netip.MustParseAddr("100.101.102.103"), Port: 7341, Kind: KindTailnet}
	p80 := ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 80, Kind: KindLoopback}
	cases := []struct {
		addr   ListenAddress
		allow  []string
		accept map[string]string // Host → required Origin
		reject []string
	}{
		{addr: v4, accept: map[string]string{"127.0.0.1:7341": "http://127.0.0.1:7341", "localhost:7341": "http://localhost:7341", "LOCALHOST:7341": "http://localhost:7341"},
			reject: []string{"127.0.0.1", "localhost", "127.0.0.1:7342", "evil.example:7341", "127.0.0.2:7341", "[::1]:7341", ""}},
		{addr: v6, accept: map[string]string{"[::1]:9000": "http://[::1]:9000", "localhost:9000": "http://localhost:9000"},
			reject: []string{"127.0.0.1:9000", "::1:9000", "[::1]"}},
		{addr: tn, accept: map[string]string{"100.101.102.103:7341": "http://100.101.102.103:7341"},
			reject: []string{"localhost:7341", "127.0.0.1:7341"}},
		// Browsers drop the default port from Host and Origin (review pass 1).
		{addr: p80, accept: map[string]string{"127.0.0.1": "http://127.0.0.1", "localhost": "http://localhost",
			"127.0.0.1:80": "http://127.0.0.1:80", "localhost:80": "http://localhost:80"},
			reject: []string{"127.0.0.1:8080", "evil.example"}},
		{addr: v4, allow: []string{"box.example.ts.net"},
			accept: map[string]string{"box.example.ts.net": "https://box.example.ts.net", "box.example.ts.net:7341": "https://box.example.ts.net:7341", "localhost:7341": "http://localhost:7341"},
			reject: []string{"other.example.ts.net", "box.example.ts.net:8443", "evil.box.example.ts.net"}},
	}
	for _, c := range cases {
		h := AllowedHosts(c.addr, c.allow)
		for host, origin := range c.accept {
			got, ok := h.Origin(host)
			if !ok || got != origin {
				t.Errorf("%v %v: Host %q → %q,%v; want %q", c.addr, c.allow, host, got, ok, origin)
			}
		}
		for _, host := range c.reject {
			if got, ok := h.Origin(host); ok {
				t.Errorf("%v %v: Host %q accepted (%q)", c.addr, c.allow, host, got)
			}
		}
	}
}
