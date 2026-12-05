package dashboard

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Kind is the class of an accepted listen address.
type Kind string

const (
	KindLoopback Kind = "loopback"
	KindTailnet  Kind = "tailnet"
)

// DefaultListen is the listen address used without --listen (FR-002).
const DefaultListen = "127.0.0.1:7341"

// ListenAddress is a validated listen address (data-model ListenAddress).
type ListenAddress struct {
	IP   netip.Addr
	Port int // 0 asks the system for a free port; see listenOn
	Kind Kind
}

func (a ListenAddress) String() string { return netip.AddrPortFrom(a.IP, uint16(a.Port)).String() }

// UsageError is malformed input (exit 2).
type UsageError struct{ Msg string }

func (e *UsageError) Error() string { return e.Msg }

// RefusedError is input that is well formed but not allowed (exit 5).
type RefusedError struct{ Msg string }

func (e *RefusedError) Error() string { return e.Msg }

// InterfaceAddrs lists the addresses assigned to this host's interfaces; it
// is a seam so tests can inject interface lists.
type InterfaceAddrs func() ([]netip.Addr, error)

// tailnetPrefixes are the Tailscale address ranges (research R2). The IPv4
// range is shared with other CGNAT uses; an address there must still be
// assigned to this host, and every authentication check applies.
var tailnetPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fd7a:115c:a1e0::/48"),
}

// SystemInterfaceAddrs reads this host's interface addresses. It only reads
// local interface state; it never opens a connection.
func SystemInterfaceAddrs() ([]netip.Addr, error) {
	list, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var out []netip.Addr
	for _, a := range list {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if addr, ok := netip.AddrFromSlice(ip); ok {
			out = append(out, addr.Unmap())
		}
	}
	return out, nil
}

// ParseListen validates a --listen value (FR-002…FR-004; research R2). Only a
// literal IP is accepted, so no DNS answer can change between check and bind:
// a loopback address, or an address inside a Tailscale range that is assigned
// to this host. Everything else is refused before any listener exists. The
// interface list is read only for a tailnet-range address; when it cannot be
// read, that address is refused (fail closed).
func ParseListen(s string, addrs InterfaceAddrs) (ListenAddress, error) {
	ap, err := netip.ParseAddrPort(s)
	if err != nil {
		if host, port, ok := splitHostPort(s); ok && host != "" && validPort(port) && !isIPLiteral(host) {
			return ListenAddress{}, &RefusedError{Msg: fmt.Sprintf("listen address %q: %q is not a literal IP address; host names are refused", s, host)}
		}
		return ListenAddress{}, &UsageError{Msg: fmt.Sprintf("--listen %q must be <ip>:<port> with a port from 0 to 65535 (IPv6 in brackets)", s)}
	}
	ip, port := ap.Addr(), int(ap.Port())
	refuse := func(why string) (ListenAddress, error) {
		return ListenAddress{}, &RefusedError{Msg: fmt.Sprintf("listen address %s refused: %s; only loopback or this host's own Tailscale address is allowed", s, why)}
	}
	switch {
	case ip.Zone() != "":
		return refuse("scoped (zoned) addresses are not allowed")
	case ip.Is4In6():
		return refuse("IPv4-mapped IPv6 addresses are not allowed; use the IPv4 form")
	case ip.IsLoopback():
		return ListenAddress{IP: ip, Port: port, Kind: KindLoopback}, nil
	case inTailnet(ip):
		local, err := addrs()
		if err != nil {
			return refuse(fmt.Sprintf("cannot determine this host's interface addresses (%v)", err))
		}
		for _, a := range local {
			if a.WithZone("") == ip {
				return ListenAddress{IP: ip, Port: port, Kind: KindTailnet}, nil
			}
		}
		return refuse("it is in a Tailscale range but not assigned to this host")
	case ip.IsUnspecified():
		return refuse("wildcard address would listen on every interface")
	case ip.IsPrivate():
		return refuse("private network (LAN) address")
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast():
		return refuse("link-local address")
	case ip.IsMulticast() || ip.IsInterfaceLocalMulticast():
		return refuse("multicast address")
	default:
		return refuse("public or other non-loopback address")
	}
}

func inTailnet(ip netip.Addr) bool {
	for _, p := range tailnetPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// splitHostPort splits "host:port" or "[host]:port" without resolving
// anything.
func splitHostPort(s string) (host, port string, ok bool) {
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]:")
		if end < 0 {
			return "", "", false
		}
		return s[1:end], s[end+2:], true
	}
	i := strings.LastIndexByte(s, ':')
	if i < 0 || strings.Contains(s[:i], ":") {
		return "", "", false
	}
	return s[:i], s[i+1:], true
}

func validPort(p string) bool {
	if p == "" || len(p) > 5 || strings.TrimLeft(p, "0123456789") != "" {
		return false
	}
	n, err := strconv.Atoi(p)
	return err == nil && n <= 65535
}

// isIPLiteral reports whether s (optionally in brackets) is an IP address.
func isIPLiteral(s string) bool {
	_, err := netip.ParseAddr(strings.TrimSuffix(strings.TrimPrefix(s, "["), "]"))
	return err == nil
}

// listener lets server.go hold a listener without importing net.
type listener = net.Listener

// listenOn binds a validated address and returns it with the port actually
// bound (port 0 lets the system choose; the allowed hosts and printed URL use
// the bound port).
func listenOn(a ListenAddress) (listener, ListenAddress, error) {
	ln, err := net.Listen("tcp", a.String())
	if err != nil {
		return nil, a, err
	}
	bound := a
	if ta, ok := ln.Addr().(*net.TCPAddr); ok {
		bound.Port = ta.Port
	}
	return ln, bound, nil
}
