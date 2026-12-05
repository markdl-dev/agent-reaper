package dashboard

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func addrs(list ...string) InterfaceAddrs {
	return func() ([]netip.Addr, error) {
		var out []netip.Addr
		for _, s := range list {
			out = append(out, netip.MustParseAddr(s))
		}
		return out, nil
	}
}

func failingAddrs() ([]netip.Addr, error) { return nil, errors.New("interface list unavailable") }

// T004 — listen validation (FR-002…FR-004; data-model ListenAddress).
func TestParseListen(t *testing.T) {
	local := addrs("127.0.0.1", "::1", "192.168.1.20", "100.101.102.103", "fd7a:115c:a1e0::1234")
	cases := []struct {
		in       string
		addrs    InterfaceAddrs
		kind     Kind
		port     int
		refused  bool // exit 5
		usage    bool // exit 2
		contains string
	}{
		{in: "127.0.0.1:7341", kind: KindLoopback, port: 7341},
		{in: "127.0.0.2:8000", kind: KindLoopback, port: 8000},
		{in: "[::1]:7341", kind: KindLoopback, port: 7341},
		{in: "127.0.0.1:0", kind: KindLoopback, port: 0},
		{in: "100.101.102.103:7341", kind: KindTailnet, port: 7341},
		{in: "[fd7a:115c:a1e0::1234]:7341", kind: KindTailnet, port: 7341},
		{in: "0.0.0.0:7341", refused: true, contains: "wildcard"},
		{in: "[::]:0", refused: true, contains: "wildcard"},
		{in: "192.168.1.20:7341", refused: true, contains: "private"},
		{in: "10.0.0.5:7341", refused: true, contains: "private"},
		{in: "172.16.0.1:7341", refused: true, contains: "private"},
		{in: "[fd00::1]:7341", refused: true, contains: "private"},
		{in: "169.254.10.10:7341", refused: true, contains: "link-local"},
		{in: "[fe80::1]:7341", refused: true, contains: "link-local"},
		{in: "[fe80::1%en0]:7341", refused: true},
		{in: "8.8.8.8:7341", refused: true, contains: "public"},
		{in: "[2001:db8::1]:7341", refused: true, contains: "public"},
		{in: "224.0.0.1:7341", refused: true},
		{in: "[::ffff:127.0.0.1]:7341", refused: true},
		{in: "100.64.0.9:7341", refused: true, contains: "not assigned"},
		{in: "[fd7a:115c:a1e0::9]:7341", refused: true, contains: "not assigned"},
		{in: "localhost:7341", refused: true, contains: "not a literal IP"},
		{in: "box.example.ts.net:7341", refused: true, contains: "not a literal IP"},
		{in: "127.0.0.1", usage: true},
		{in: "127.0.0.1:", usage: true},
		{in: "127.0.0.1:70000", usage: true},
		{in: "127.0.0.1:-1", usage: true},
		{in: ":7341", usage: true},
		{in: "", usage: true},
		{in: "[::1:7341", usage: true},
		// Interface lookup failure: only loopback stays allowed (FR-004).
		{in: "100.101.102.103:7341", addrs: failingAddrs, refused: true, contains: "cannot determine"},
		{in: "127.0.0.1:7341", addrs: failingAddrs, kind: KindLoopback, port: 7341},
	}
	for _, c := range cases {
		lookup := c.addrs
		if lookup == nil {
			lookup = local
		}
		got, err := ParseListen(c.in, lookup)
		var re *RefusedError
		var ue *UsageError
		switch {
		case c.refused:
			if !errors.As(err, &re) {
				t.Errorf("%q: want refusal, got %v (%+v)", c.in, err, got)
			} else if c.contains != "" && !strings.Contains(re.Error(), c.contains) {
				t.Errorf("%q: refusal %q does not mention %q", c.in, re.Error(), c.contains)
			}
		case c.usage:
			if !errors.As(err, &ue) {
				t.Errorf("%q: want usage error, got %v (%+v)", c.in, err, got)
			}
		default:
			if err != nil {
				t.Errorf("%q: unexpected error %v", c.in, err)
				continue
			}
			if got.Kind != c.kind || got.Port != c.port {
				t.Errorf("%q: got %+v, want kind %s port %d", c.in, got, c.kind, c.port)
			}
		}
	}
}

// The tailnet range test happens only after the interface list is consulted;
// a loopback address never needs it (no lookup at all).
func TestParseListenLoopbackDoesNotLookUpInterfaces(t *testing.T) {
	called := false
	lookup := func() ([]netip.Addr, error) { called = true; return nil, nil }
	if _, err := ParseListen("127.0.0.1:7341", lookup); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("interface lookup ran for a loopback address")
	}
}

func TestListenAddressString(t *testing.T) {
	for in, want := range map[string]string{"127.0.0.1:7341": "127.0.0.1:7341", "[::1]:80": "[::1]:80"} {
		a, err := ParseListen(in, addrs())
		if err != nil {
			t.Fatal(err)
		}
		if a.String() != want {
			t.Errorf("%q: String() = %q", in, a.String())
		}
	}
}
