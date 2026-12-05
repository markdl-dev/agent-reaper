package dashboard

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

// hostData is a marker that appears only in collected process data; refused
// responses must never contain it.
const hostData = "hostdata-marker-proc"

const testHost = "127.0.0.1:7341"
const testOrigin = "http://127.0.0.1:7341"

func fakeResult(now time.Time) *classify.Result {
	start := now.Add(-time.Hour).Truncate(time.Microsecond)
	p := &proc.Process{
		Identity: proc.Identity{PID: 4242, StartTime: start, UID: os.Getuid(), Executable: "/opt/fake/" + hostData},
		PPID:     1, Comm: hostData, Argv: []string{hostData, "--port", "1"},
	}
	snap := &proc.Snapshot{Taken: now, Platform: "test", Processes: map[int]*proc.Process{4242: p}, Changed: map[int]bool{}}
	pol := policy.Default()
	pol.Source = "(test policy)"
	it := &classify.Item{Process: p, AgentRelated: true, Lineage: classify.LineageDetached, Activity: classify.ActivityIdle,
		Verdict: "unknown", Reason: "fake reason " + hostData}
	return &classify.Result{Snapshot: snap, Policy: pol, Items: map[int]*classify.Item{4242: it}}
}

type harness struct {
	t       *testing.T
	srv     *Server
	auth    *Auth
	token   string
	clock   *clock
	collect atomic.Int32
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	cfg := Config{
		Listen: ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect: func(context.Context) (*classify.Result, error) {
			h.collect.Add(1)
			return fakeResult(h.clock.now()), nil
		},
		Now: h.clock.now,
	}
	srv, err := newServer(context.Background(), cfg, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	return h
}

type req struct {
	method, path, host, origin string
	form                       url.Values
	cookies                    []*http.Cookie
}

func (h *harness) do(r req) *http.Response {
	h.t.Helper()
	var body io.Reader
	if r.form != nil {
		body = strings.NewReader(r.form.Encode())
	}
	if r.host == "" {
		r.host = testHost
	}
	hr := httptest.NewRequest(r.method, r.path, body) // origin-form target, as a browser sends
	hr.Host = r.host
	if r.form != nil {
		hr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if r.origin != "" {
		hr.Header.Set("Origin", r.origin)
	}
	for _, c := range r.cookies {
		hr.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.srv.ServeHTTP(w, hr)
	return w.Result()
}

func bodyOf(t *testing.T, r *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// at returns path p under the session's secret prefix (its cookie path).
func at(sc *http.Cookie, p string) string { return strings.TrimSuffix(sc.Path, "/") + p }

func cookie(r *http.Response, name string) *http.Cookie {
	for _, c := range r.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// loginForm loads the login form and returns its CSRF field and cookie.
func (h *harness) loginForm() (string, *http.Cookie) {
	h.t.Helper()
	r := h.do(req{method: "GET", path: "/login"})
	if r.StatusCode != 200 {
		h.t.Fatalf("GET /login: %d", r.StatusCode)
	}
	m := csrfField.FindStringSubmatch(bodyOf(h.t, r))
	c := cookie(r, loginCookie)
	if m == nil || c == nil {
		h.t.Fatal("login form without CSRF field or cookie")
	}
	return m[1], c
}

// login performs a full login and returns the session cookie.
func (h *harness) login() *http.Cookie {
	h.t.Helper()
	csrf, lc := h.loginForm()
	r := h.do(req{method: "POST", path: "/login", origin: testOrigin, form: url.Values{"csrf": {csrf}, "token": {h.token}}, cookies: []*http.Cookie{lc}})
	if r.StatusCode != http.StatusSeeOther {
		h.t.Fatalf("login: %d %s", r.StatusCode, bodyOf(h.t, r))
	}
	sc := cookie(r, sessionCookie)
	if sc == nil {
		h.t.Fatal("no session cookie")
	}
	return sc
}

var requiredHeaders = map[string]string{
	"Content-Security-Policy":      "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
	"X-Content-Type-Options":       "nosniff",
	"Referrer-Policy":              "no-referrer",
	"X-Frame-Options":              "DENY",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
	"Cache-Control":                "no-store",
}

func checkHeaders(t *testing.T, what string, r *http.Response) {
	t.Helper()
	for k, v := range requiredHeaders {
		if got := r.Header.Get(k); got != v {
			t.Errorf("%s: %s = %q, want %q", what, k, got, v)
		}
	}
	if pp := r.Header.Get("Permissions-Policy"); !strings.Contains(pp, "camera=()") || !strings.Contains(pp, "geolocation=()") {
		t.Errorf("%s: Permissions-Policy %q does not deny features", what, pp)
	}
}

// T009 — security headers on every response, including refusals (FR-051).
func TestGuardHeadersEverywhere(t *testing.T) {
	h := newHarness(t)
	sc := h.login()
	for name, r := range map[string]req{
		"login":       {method: "GET", path: "/login"},
		"static":      {method: "GET", path: "/static/style.css"},
		"401":         {method: "GET", path: "/"},
		"421":         {method: "GET", path: "/", host: "evil.example:7341"},
		"405":         {method: "PUT", path: "/"},
		"403":         {method: "POST", path: "/login"},
		"404-authed":  {method: "GET", path: at(sc, "/nope"), cookies: []*http.Cookie{sc}},
		"404-unauth":  {method: "GET", path: "/nope"},
		"head-static": {method: "HEAD", path: "/static/style.css"},
	} {
		checkHeaders(t, name, h.do(r))
	}
}

// T009 — Host check first on every route, 421, no data (FR-015).
func TestGuardHostFirst(t *testing.T) {
	h := newHarness(t)
	sc := h.login()
	for _, host := range []string{"evil.example:7341", "127.0.0.1", "127.0.0.1:7342", "localhost", "[::1]:7341", "attacker.localhost:7341"} {
		for _, r := range []req{
			{method: "GET", path: "/"},
			{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}},
			{method: "GET", path: "/login"},
			{method: "GET", path: "/static/style.css"},
			{method: "POST", path: "/login", origin: "http://" + host},
			{method: "POST", path: at(sc, "/logout"), origin: "http://" + host, cookies: []*http.Cookie{sc}},
			{method: "PUT", path: "/x"},
		} {
			r.host = host
			resp := h.do(r)
			body := bodyOf(t, resp)
			if resp.StatusCode != http.StatusMisdirectedRequest {
				t.Errorf("Host %q %s %s: %d", host, r.method, r.path, resp.StatusCode)
			}
			if strings.Contains(body, hostData) || strings.Contains(body, "csrf") || cookie(resp, loginCookie) != nil {
				t.Errorf("Host %q %s %s: refused response carries data: %q", host, r.method, r.path, body)
			}
		}
	}
	// localhost with the right port is accepted.
	if r := h.do(req{method: "GET", path: "/login", host: "localhost:7341"}); r.StatusCode != 200 {
		t.Errorf("localhost:7341: %d", r.StatusCode)
	}
}

// T009 — method rules: 405 for wrong methods; GET changes nothing (FR-019).
func TestGuardMethods(t *testing.T) {
	h := newHarness(t)
	sc := h.login()
	for _, r := range []req{
		{method: "PUT", path: "/"}, {method: "DELETE", path: "/login"}, {method: "POST", path: "/"},
		{method: "GET", path: at(sc, "/logout"), cookies: []*http.Cookie{sc}}, {method: "PATCH", path: "/static/style.css"},
		{method: "POST", path: "/static/style.css", origin: testOrigin}, {method: "OPTIONS", path: "/login"},
		{method: "POST", path: at(sc, "/process/4242-1"), origin: testOrigin, cookies: []*http.Cookie{sc}},
	} {
		if resp := h.do(r); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: %d", r.method, r.path, resp.StatusCode)
		}
	}
	// GET /logout did not end the session; GET /login?token= does not log in.
	if _, ok := h.auth.Session(sc.Value); !ok {
		t.Fatal("a GET request ended the session")
	}
	r := h.do(req{method: "GET", path: "/login?token=" + url.QueryEscape(h.token)})
	if cookie(r, sessionCookie) != nil {
		t.Fatal("GET /login with a token logged in")
	}
}

// T009 — Origin and CSRF on every POST (FR-017, FR-018).
func TestGuardOriginAndCSRF(t *testing.T) {
	h := newHarness(t)
	csrf, lc := h.loginForm()
	good := url.Values{"csrf": {csrf}, "token": {h.token}}
	for name, r := range map[string]req{
		"no origin":      {method: "POST", path: "/login", form: good, cookies: []*http.Cookie{lc}},
		"foreign origin": {method: "POST", path: "/login", origin: "http://evil.example", form: good, cookies: []*http.Cookie{lc}},
		"null origin":    {method: "POST", path: "/login", origin: "null", form: good, cookies: []*http.Cookie{lc}},
		"https origin":   {method: "POST", path: "/login", origin: "https://127.0.0.1:7341", form: good, cookies: []*http.Cookie{lc}},
		"other host origin": {method: "POST", path: "/login", origin: "http://localhost:7341", form: good,
			cookies: []*http.Cookie{lc}},
		"no csrf field":  {method: "POST", path: "/login", origin: testOrigin, form: url.Values{"token": {h.token}}, cookies: []*http.Cookie{lc}},
		"wrong csrf":     {method: "POST", path: "/login", origin: testOrigin, form: url.Values{"csrf": {"x" + csrf}, "token": {h.token}}, cookies: []*http.Cookie{lc}},
		"no csrf cookie": {method: "POST", path: "/login", origin: testOrigin, form: good},
	} {
		resp := h.do(r)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
		if cookie(resp, sessionCookie) != nil {
			t.Errorf("%s: session issued", name)
		}
	}
	// None of the refused attempts consumed the token or counted as a failed
	// login (the nonce of the refused attempts is spent, so load a new form).
	sc := h.login()

	// Logout: Origin and the session's CSRF token are both required.
	s, _ := h.auth.Session(sc.Value)
	for name, r := range map[string]req{
		"no origin":      {method: "POST", path: at(sc, "/logout"), form: url.Values{"csrf": {s.CSRF}}, cookies: []*http.Cookie{sc}},
		"foreign origin": {method: "POST", path: at(sc, "/logout"), origin: "http://evil.example", form: url.Values{"csrf": {s.CSRF}}, cookies: []*http.Cookie{sc}},
		"no csrf":        {method: "POST", path: at(sc, "/logout"), origin: testOrigin, cookies: []*http.Cookie{sc}},
		"wrong csrf":     {method: "POST", path: at(sc, "/logout"), origin: testOrigin, form: url.Values{"csrf": {csrf}}, cookies: []*http.Cookie{sc}},
		"no session":     {method: "POST", path: at(sc, "/logout"), origin: testOrigin, form: url.Values{"csrf": {s.CSRF}}},
	} {
		if resp := h.do(r); resp.StatusCode != http.StatusForbidden {
			t.Errorf("logout %s: %d", name, resp.StatusCode)
		}
	}
	if _, ok := h.auth.Session(sc.Value); !ok {
		t.Fatal("a refused logout ended the session")
	}
	resp := h.do(req{method: "POST", path: at(sc, "/logout"), origin: testOrigin, form: url.Values{"csrf": {s.CSRF}}, cookies: []*http.Cookie{sc}})
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login" {
		t.Fatalf("logout: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if _, ok := h.auth.Session(sc.Value); ok {
		t.Fatal("logout did not end the session")
	}
}

// T009 — protected routes without a session: 401 with the login page and no
// host data; nothing is collected (FR-016).
func TestGuardSessionRequired(t *testing.T) {
	h := newHarness(t)
	bad := &http.Cookie{Name: sessionCookie, Value: "forged"}
	for _, r := range []req{
		{method: "GET", path: "/"}, {method: "GET", path: "/process/4242-1"}, {method: "GET", path: "/nope"},
		{method: "GET", path: "/", cookies: []*http.Cookie{bad}}, {method: "HEAD", path: "/"},
		{method: "GET", path: "/", origin: "http://evil.example"},
	} {
		resp := h.do(r)
		body := bodyOf(t, resp)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s %s: %d", r.method, r.path, resp.StatusCode)
		}
		if strings.Contains(body, hostData) {
			t.Errorf("%s %s: 401 body carries host data", r.method, r.path)
		}
		if r.method == "GET" && !strings.Contains(body, `name="token"`) {
			t.Errorf("%s %s: 401 body is not the login page", r.method, r.path)
		}
	}
	if n := h.collect.Load(); n != 0 {
		t.Fatalf("%d collections ran for unauthenticated requests", n)
	}
}

// T009 — check order: Host → method → Origin/CSRF → session.
func TestGuardOrder(t *testing.T) {
	h := newHarness(t)
	for name, c := range map[string]struct {
		r    req
		want int
	}{
		"host before method":    {req{method: "PUT", path: "/", host: "evil.example:7341"}, 421},
		"method before origin":  {req{method: "PUT", path: "/", origin: "http://evil.example"}, 405},
		"origin before session": {req{method: "POST", path: "/s/" + strings.Repeat("A", 43) + "/logout", origin: "http://evil.example"}, 403},
		"csrf before session":   {req{method: "POST", path: "/s/" + strings.Repeat("A", 43) + "/logout", origin: testOrigin}, 403},
		"session for GET":       {req{method: "GET", path: "/", origin: "http://evil.example"}, 401},
	} {
		if resp := h.do(c.r); resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", name, resp.StatusCode, c.want)
		}
	}
}

// Successful login: cookie attributes (FR-010; contracts/serve.md Cookies).
func TestLoginCookies(t *testing.T) {
	h := newHarness(t)
	_, lc := h.loginForm()
	if !lc.HttpOnly || lc.SameSite != http.SameSiteStrictMode || lc.Path != "/login" || lc.MaxAge != 600 {
		t.Errorf("login cookie attributes: %+v", lc)
	}
	sc := h.login()
	if !sc.HttpOnly || sc.SameSite != http.SameSiteStrictMode || !strings.HasPrefix(sc.Path, "/s/") || sc.Domain != "" || sc.MaxAge != 0 || sc.Secure {
		t.Errorf("session cookie attributes: %+v", sc)
	}
	// Bad token: 401 with the form; rate limit: 429.
	for i := 0; i < 5; i++ {
		csrf, lc := h.loginForm()
		r := h.do(req{method: "POST", path: "/login", origin: testOrigin, form: url.Values{"csrf": {csrf}, "token": {"wrong"}}, cookies: []*http.Cookie{lc}})
		if r.StatusCode != http.StatusUnauthorized {
			t.Fatalf("bad token %d: %d", i, r.StatusCode)
		}
	}
	csrf, lc2 := h.loginForm()
	r := h.do(req{method: "POST", path: "/login", origin: testOrigin, form: url.Values{"csrf": {csrf}, "token": {"wrong"}}, cookies: []*http.Cookie{lc2}})
	if r.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate limit: %d", r.StatusCode)
	}
}

// Review pass 6 (P1): browsers send cookies to every port of a host name, so
// the session cookie is scoped to a random secret path prefix and accepted
// only there; a sibling service that receives no such path never gets it,
// and a cookie replayed elsewhere is refused.
func TestSessionBoundToSecretPrefix(t *testing.T) {
	h := newHarness(t)
	csrf, lc := h.loginForm()
	r := h.do(req{method: "POST", path: "/login", origin: testOrigin, form: url.Values{"csrf": {csrf}, "token": {h.token}}, cookies: []*http.Cookie{lc}})
	sc := cookie(r, sessionCookie)
	loc := r.Header.Get("Location")
	m := regexp.MustCompile(`^/s/([A-Za-z0-9_-]{43})/$`).FindStringSubmatch(loc)
	if r.StatusCode != http.StatusSeeOther || sc == nil || m == nil {
		t.Fatalf("login: %d, Location %q", r.StatusCode, loc)
	}
	if sc.Path != loc {
		t.Fatalf("session cookie path %q, want the secret prefix %q", sc.Path, loc)
	}
	other, _ := h.auth.newSession()
	otherSess, _ := h.auth.Session(other)
	for name, p := range map[string]string{
		"root": "/", "process": "/process/1-1", "other prefix": "/s/" + otherSess.Prefix + "/",
		"forged prefix": "/s/" + strings.Repeat("A", 43) + "/", "short prefix": "/s/x/",
	} {
		if resp := h.do(req{method: "GET", path: p, cookies: []*http.Cookie{sc}}); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s (%s): %d, want 401", name, p, resp.StatusCode)
		}
	}
	if resp := h.do(req{method: "GET", path: loc + "nope", cookies: []*http.Cookie{sc}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown page under the prefix: %d", resp.StatusCode)
	}
	if resp := h.do(req{method: "GET", path: loc, cookies: []*http.Cookie{sc}}); resp.StatusCode == http.StatusUnauthorized {
		t.Errorf("own prefix refused")
	}
	// Logout lives under the prefix too; another prefix cannot end it.
	s, _ := h.auth.Session(sc.Value)
	if resp := h.do(req{method: "POST", path: "/s/" + otherSess.Prefix + "/logout", origin: testOrigin, form: url.Values{"csrf": {s.CSRF}}, cookies: []*http.Cookie{sc}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("logout on another prefix: %d", resp.StatusCode)
	}
	resp := h.do(req{method: "POST", path: loc + "logout", origin: testOrigin, form: url.Values{"csrf": {s.CSRF}}, cookies: []*http.Cookie{sc}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if c := cookie(resp, sessionCookie); c == nil || c.Path != loc || c.MaxAge >= 0 {
		t.Errorf("logout did not clear the scoped cookie: %+v", c)
	}
}
