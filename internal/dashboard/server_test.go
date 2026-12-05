package dashboard

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

// T010 — server limits (FR-052; research R8).
func TestHTTPServerLimits(t *testing.T) {
	h := newHarness(t)
	hs := h.srv.httpServer()
	if hs.ReadHeaderTimeout != 5*time.Second || hs.ReadTimeout != 10*time.Second || hs.WriteTimeout != 30*time.Second || hs.IdleTimeout != 60*time.Second {
		t.Errorf("timeouts: header %v read %v write %v idle %v", hs.ReadHeaderTimeout, hs.ReadTimeout, hs.WriteTimeout, hs.IdleTimeout)
	}
	if hs.ErrorLog == nil {
		t.Error("server log not replaced: the default logger could print request details")
	}
}

func startLoopback(t *testing.T, h *harness) string {
	t.Helper()
	ln, bound, err := listenOn(ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 0, Kind: KindLoopback})
	if err != nil {
		t.Fatal(err)
	}
	if bound.Port == 0 {
		t.Fatal("bound port not reported")
	}
	h.srv.setListen(bound)
	hs := h.srv.httpServer()
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hs.Shutdown(ctx)
	})
	return bound.String()
}

func rawRequest(t *testing.T, addr, raw string) int {
	t.Helper()
	code, _ := rawResponse(t, addr, raw)
	return code
}

func rawResponse(t *testing.T, addr, raw string) (int, http.Header) {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header
}

func TestRequestLimitsOverTheWire(t *testing.T) {
	h := newHarness(t)
	addr := startLoopback(t, h)

	// Header over 16 KiB → 431; a normal-size header is fine.
	big := strings.Repeat("a", 17<<10)
	got, hdr := rawResponse(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\nX-Big: %s\r\n\r\n", addr, big))
	if got != http.StatusRequestHeaderFieldsTooLarge || hdr.Get("Content-Security-Policy") == "" || hdr.Get("X-Frame-Options") != "DENY" {
		t.Errorf("17 KiB header: %d, security headers %q", got, hdr.Get("Content-Security-Policy"))
	}
	// Many small headers add up the same way.
	var many strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&many, "X-H%d: %s\r\n", i, strings.Repeat("b", 40))
	}
	if got := rawRequest(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\n%s\r\n", addr, many.String())); got != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("many headers: %d", got)
	}
	// The 16 KiB limit applies to the request line and headers as parsed:
	// whitespace net/http trims from a value is not counted, so a padded head
	// over 16 KiB raw but small parsed is served (decision DR-020).
	pad := strings.Repeat(" ", 20<<10)
	if got := rawRequest(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\nX-Pad:%sv\r\n\r\n", addr, pad)); got != http.StatusOK {
		t.Errorf("whitespace-padded 20 KiB head: %d", got)
	}
	// Raw heads past net/http's backstop (64 KiB + 4 KiB) are refused by
	// net/http itself before any dashboard code runs: its fixed 431 carries
	// none of the dashboard's security headers (the documented exception).
	huge := strings.Repeat("a", 70<<10)
	got, hdr = rawResponse(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\nX-Huge: %s\r\n\r\n", addr, huge))
	if got != http.StatusRequestHeaderFieldsTooLarge || hdr.Get("Content-Security-Policy") != "" {
		t.Errorf("70 KiB head: %d (CSP %q); want net/http's own 431", got, hdr.Get("Content-Security-Policy"))
	}
	ok := strings.Repeat("a", 8<<10)
	if got := rawRequest(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\nX-Ok: %s\r\n\r\n", addr, ok)); got != http.StatusOK {
		t.Errorf("8 KiB header: %d", got)
	}

	// Absolute-form target → 400, even with an allowed Host.
	if got := rawRequest(t, addr, fmt.Sprintf("GET http://%s/login HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)); got != http.StatusBadRequest {
		t.Errorf("absolute-form: %d", got)
	}
	if got := rawRequest(t, addr, fmt.Sprintf("OPTIONS * HTTP/1.1\r\nHost: %s\r\n\r\n", addr)); got != http.StatusBadRequest {
		t.Errorf("asterisk-form: %d", got)
	}

	// Body over 4 KiB → 413, declared or chunked.
	form := url.Values{"csrf": {"x"}, "token": {strings.Repeat("t", 5<<10)}}.Encode()
	origin := "http://" + addr
	if got := rawRequest(t, addr, fmt.Sprintf("POST /login HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\n%s", addr, origin, len(form), form)); got != http.StatusRequestEntityTooLarge {
		t.Errorf("5 KiB body: %d", got)
	}
	chunk := fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(form), form)
	if got := rawRequest(t, addr, fmt.Sprintf("POST /login HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nTransfer-Encoding: chunked\r\n\r\n%s", addr, origin, chunk)); got != http.StatusRequestEntityTooLarge {
		t.Errorf("5 KiB chunked body: %d", got)
	}
	// Bodies the handler never reads are still limited (review pass 1).
	plainBody := strings.Repeat("x", 5<<10)
	plainChunk := fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", len(plainBody), plainBody)
	if got := rawRequest(t, addr, fmt.Sprintf("POST /login HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\n\r\n%s", addr, origin, plainChunk)); got != http.StatusRequestEntityTooLarge {
		t.Errorf("5 KiB chunked text/plain body: %d", got)
	}
	if got := rawRequest(t, addr, fmt.Sprintf("GET /login HTTP/1.1\r\nHost: %s\r\nTransfer-Encoding: chunked\r\n\r\n%s", addr, plainChunk)); got != http.StatusRequestEntityTooLarge {
		t.Errorf("5 KiB chunked GET body: %d", got)
	}
	// The allowed hosts follow the bound port, not the requested port 0.
	if got := rawRequest(t, addr, "GET /login HTTP/1.1\r\nHost: 127.0.0.1:0\r\n\r\n"); got != http.StatusMisdirectedRequest {
		t.Errorf("Host with port 0: %d", got)
	}
}
