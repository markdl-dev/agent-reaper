package dashboard

import (
	"fmt"
	"strconv"
	"strings"
)

// Hosts maps each accepted Host header value (lower case) to the Origin a
// state-changing request with that Host must carry (research R5, R5a).
type Hosts struct{ origin map[string]string }

// AllowedHosts derives the accepted hosts from the bound listen address and
// the validated --allow-host names. Loopback listeners accept their address
// and localhost with the port; a tailnet listener only its exact address.
// Each --allow-host name is the `tailscale serve` HTTPS route, accepted with
// no port or with the listen port.
func AllowedHosts(a ListenAddress, allow []string) Hosts {
	h := Hosts{origin: map[string]string{}}
	port := strconv.Itoa(a.Port)
	addr := strings.ToLower(a.String())
	h.origin[addr] = "http://" + addr
	if a.Kind == KindLoopback {
		h.origin["localhost:"+port] = "http://localhost:" + port
	}
	if a.Port == 80 {
		// Browsers omit the default port from Host and Origin.
		ip := strings.ToLower(strings.TrimSuffix(addr, ":80"))
		h.origin[ip] = "http://" + ip
		if a.Kind == KindLoopback {
			h.origin["localhost"] = "http://localhost"
		}
	}
	for _, name := range allow {
		h.origin[name] = "https://" + name
		h.origin[name+":"+port] = "https://" + name + ":" + port
	}
	return h
}

// Origin returns the Origin required for a request with this Host, and
// whether the Host is accepted at all.
func (h Hosts) Origin(host string) (string, bool) {
	o, ok := h.origin[strings.ToLower(host)]
	return o, ok
}

// ValidateAllowHost checks an --allow-host value (data-model
// AllowedHosts.AllowHost): a lower-case DNS name with at least one dot, no
// wildcard, not an IP literal, at most 253 bytes, labels of letters, digits
// and inner hyphens. Upper case is normalised; anything else is a usage error.
func ValidateAllowHost(s string) (string, error) {
	name := strings.ToLower(s)
	bad := func(why string) (string, error) {
		return "", &UsageError{Msg: fmt.Sprintf("--allow-host %q: %s", s, why)}
	}
	switch {
	case name == "":
		return bad("empty name")
	case len(name) > 253:
		return bad("longer than 253 bytes")
	case strings.Contains(name, "*"):
		return bad("wildcards are not allowed")
	case isIPLiteral(name):
		return bad("IP addresses are not allowed; use --listen for a tailnet address")
	case !strings.Contains(name, "."):
		return bad("must be a full DNS name such as <machine>.<tailnet>.ts.net")
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return bad("not a valid DNS name")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return bad("not a valid DNS name")
			}
		}
	}
	return name, nil
}
