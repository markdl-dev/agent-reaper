package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// Spec 004 (F04) — the dashboard against the built binary: real HTTP
// requests on an ephemeral loopback port, a temporary state directory and
// HOME, and disposable fixture processes. Nothing listens beyond loopback.

// served is a running `agent-reaper serve`.
type served struct {
	t         *testing.T
	cmd       *exec.Cmd
	addr      string // host:port actually bound
	tokenPath string
	stdout    *lineBuf
	stderr    *lineBuf
	done      chan struct{}
	code      int
}

type lineBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lineBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lineBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

var (
	urlLine   = regexp.MustCompile(`listening on http://([^/\s]+)/`)
	tokenLine = regexp.MustCompile(`(?m)login token file: (.+)$`)
)

// serve starts the binary and waits until it prints its URL and token path.
func (e *env) serve(args ...string) *served {
	e.t.Helper()
	s := &served{t: e.t, stdout: &lineBuf{}, stderr: &lineBuf{}, done: make(chan struct{})}
	s.cmd = exec.Command(binary, append([]string{"serve"}, args...)...)
	s.cmd.Env = e.vars()
	s.cmd.Stdout, s.cmd.Stderr = s.stdout, s.stderr
	if err := s.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	go func() {
		err := s.cmd.Wait()
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			s.code = ee.ExitCode()
		}
		close(s.done)
	}()
	e.t.Cleanup(func() { s.stop() })
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		out := s.stdout.String()
		u, tk := urlLine.FindStringSubmatch(out), tokenLine.FindStringSubmatch(out)
		if u != nil && tk != nil {
			s.addr = u[1]
			// The printed path is redacted like all output (long temporary
			// names may be masked), so use the state directory the test chose.
			s.tokenPath = filepath.Join(e.stateDirOf(args), "dashboard-token")
			return s
		}
		select {
		case <-s.done:
			e.t.Fatalf("serve exited %d before listening:\nstdout: %s\nstderr: %s", s.code, out, s.stderr.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	e.t.Fatalf("serve did not report its address:\n%s\n%s", s.stdout.String(), s.stderr.String())
	return nil
}

// stateDirOf is the state directory serve uses for args: --state-dir, or the
// default location under the test HOME.
func (e *env) stateDirOf(args []string) string {
	for i, a := range args {
		if a == "--state-dir" && i+1 < len(args) {
			return args[i+1]
		}
	}
	if darwin() {
		return filepath.Join(e.home, "Library", "Application Support", "agent-reaper")
	}
	return filepath.Join(e.home, "state", "agent-reaper")
}

// stop interrupts the server (it is this test's own child) and returns its
// exit code.
func (s *served) stop() int {
	select {
	case <-s.done:
		return s.code
	default:
	}
	_ = s.cmd.Process.Signal(syscall.SIGINT)
	select {
	case <-s.done:
	case <-time.After(10 * time.Second):
		s.t.Errorf("serve did not stop on interrupt")
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	return s.code
}

func (s *served) token() string {
	s.t.Helper()
	b, err := os.ReadFile(s.tokenPath)
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

var client = &http.Client{
	Timeout:       20 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

type hreq struct {
	method, path, host, origin string
	form                       url.Values
	cookies                    []*http.Cookie
	header                     map[string]string
}

type hresp struct {
	code    int
	body    string
	header  http.Header
	cookies []*http.Cookie
}

func (s *served) do(r hreq) hresp {
	s.t.Helper()
	var body io.Reader
	if r.form != nil {
		body = strings.NewReader(r.form.Encode())
	}
	if r.method == "" {
		r.method = "GET"
	}
	req, err := http.NewRequest(r.method, "http://"+s.addr+r.path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if r.host != "" {
		req.Host = r.host
	}
	if r.form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if r.origin != "" {
		req.Header.Set("Origin", r.origin)
	}
	for k, v := range r.header {
		req.Header.Set(k, v)
	}
	for _, c := range r.cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return hresp{code: resp.StatusCode, body: string(b), header: resp.Header, cookies: resp.Cookies()}
}

func (s *served) origin() string { return "http://" + s.addr }

// under returns path p under the session's secret prefix (its cookie path).
func under(sc *http.Cookie, p string) string { return strings.TrimSuffix(sc.Path, "/") + p }

func (r hresp) cookie(name string) *http.Cookie {
	for _, c := range r.cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

var formCSRF = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// loginForm loads the login form: its CSRF field and nonce cookie.
func (s *served) loginForm() (string, *http.Cookie) {
	s.t.Helper()
	r := s.do(hreq{path: "/login"})
	m := formCSRF.FindStringSubmatch(r.body)
	c := r.cookie("agent_reaper_login")
	if r.code != 200 || m == nil || c == nil {
		s.t.Fatalf("login form: %d", r.code)
	}
	return m[1], c
}

func (s *served) tryLogin(tok string) hresp {
	s.t.Helper()
	csrf, lc := s.loginForm()
	return s.do(hreq{method: "POST", path: "/login", origin: s.origin(), form: url.Values{"csrf": {csrf}, "token": {tok}}, cookies: []*http.Cookie{lc}})
}

func (s *served) login() *http.Cookie {
	s.t.Helper()
	r := s.tryLogin(s.token())
	c := r.cookie("agent_reaper_session")
	if r.code != http.StatusSeeOther || c == nil {
		s.t.Fatalf("login: %d %s", r.code, r.body)
	}
	return c
}

// sessionCSRF reads the logout form's CSRF field from an authenticated page.
func (s *served) sessionCSRF(sc *http.Cookie) string {
	s.t.Helper()
	r := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
	m := formCSRF.FindStringSubmatch(r.body)
	if r.code != 200 || m == nil {
		s.t.Fatalf("inventory page: %d", r.code)
	}
	return m[1]
}

func (s *served) logout(sc *http.Cookie, csrf string) hresp {
	return s.do(hreq{method: "POST", path: under(sc, "/logout"), origin: s.origin(), form: url.Values{"csrf": {csrf}}, cookies: []*http.Cookie{sc}})
}

func loopbackArgs(sd, pol string, extra ...string) []string {
	return append([]string{"--listen", "127.0.0.1:0", "--state-dir", sd, "--policy", pol}, extra...)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// T018 / SC-002, FR-003…FR-005 — refused listen values and unsafe starts
// exit before serving and write no token.
func TestServeRefusesListenAddresses(t *testing.T) {
	e := newEnv(t)
	pol := e.writePolicy("version = 1\n")
	for _, c := range []struct {
		listen string
		code   int
	}{
		{"0.0.0.0:0", 5}, {"[::]:0", 5}, {"192.168.77.1:0", 5}, {"10.1.2.3:0", 5}, {"169.254.1.1:0", 5},
		{"8.8.8.8:0", 5}, {"[2001:db8::1]:0", 5}, {"localhost:0", 5}, {"example.com:7341", 5},
		{"100.64.0.9:0", 5}, // tailnet range, not assigned here
		{"127.0.0.1", 2}, {"127.0.0.1:99999", 2}, {"", 2},
	} {
		sd := stateDir(t)
		r := e.run("serve", "--listen", c.listen, "--state-dir", sd, "--policy", pol)
		if r.code != c.code {
			t.Errorf("--listen %q: exit %d, want %d (%s)", c.listen, r.code, c.code, r.stderr)
		}
		if strings.Contains(r.stdout, "listening") || exists(filepath.Join(sd, "dashboard-token")) || exists(filepath.Join(sd, "lock")) {
			t.Errorf("--listen %q: started or wrote state before refusing", c.listen)
		}
	}

	// A port already in use: runtime error, nothing written.
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	sd := stateDir(t)
	if r := e.run("serve", "--listen", busy.Addr().String(), "--state-dir", sd, "--policy", pol); r.code != 1 || exists(filepath.Join(sd, "dashboard-token")) {
		t.Errorf("port in use: exit %d, token written %v (%s)", r.code, exists(filepath.Join(sd, "dashboard-token")), r.stderr)
	}

	// The state lock held by this test before start: exit 6 after the
	// bounded retry, nothing written, the holder's lock untouched.
	sd = stateDir(t)
	d, err := state.Open(sd, false)
	if err != nil {
		t.Fatal(err)
	}
	held, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	r := e.run(append([]string{"serve"}, loopbackArgs(sd, pol)...)...)
	if r.code != 6 || !strings.Contains(r.stderr, "state lock") {
		t.Errorf("held lock: exit %d %q", r.code, r.stderr)
	}
	if el := time.Since(start); el < 2*time.Second {
		t.Errorf("held lock: gave up after %v, before the 2 s retry", el)
	}
	if exists(filepath.Join(sd, "dashboard-token")) || exists(filepath.Join(sd, "dashboard-token.tmp")) {
		t.Error("held lock: token or temporary written")
	}
	if _, err := d.Lock(); !errors.Is(err, state.ErrBusy) {
		t.Errorf("the holder's lock was disturbed: %v", err)
	}
	// An interrupt while waiting for the lock stops serve at once: exit 0,
	// nothing written (review pass 7).
	cmd := exec.Command(binary, append([]string{"serve"}, loopbackArgs(sd, pol)...)...)
	cmd.Env = e.vars()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	_ = cmd.Process.Signal(syscall.SIGINT) // this test's own child
	start = time.Now()
	err = cmd.Wait()
	if err != nil || time.Since(start) > 1500*time.Millisecond {
		t.Errorf("interrupt during the lock wait: %v after %v", err, time.Since(start))
	}
	if exists(filepath.Join(sd, "dashboard-token")) || exists(filepath.Join(sd, "dashboard-token.tmp")) {
		t.Error("interrupted start wrote a token")
	}
	held.Release()

	// No option disables a check or enables actions.
	for _, extra := range [][]string{{"--allow-actions"}, {"--no-auth"}, {"--insecure"}, {"--disable-csrf"}, {"--no-host-check"}, {"--allow-host", "*.ts.net"}, {"--allow-host", "100.101.102.103"}, {"extra-arg"}} {
		sd := stateDir(t)
		if r := e.run(append([]string{"serve"}, loopbackArgs(sd, pol, extra...)...)...); r.code != 2 || exists(filepath.Join(sd, "dashboard-token")) {
			t.Errorf("%v: exit %d (%s)", extra, r.code, r.stderr)
		}
	}

	// Unsafe state directories are refused (exit 5) and not repaired.
	open := stateDir(t)
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	target := stateDir(t)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"mode 0755": open, "symlink": link, "missing": filepath.Join(t.TempDir(), "missing")} {
		if r := e.run(append([]string{"serve"}, loopbackArgs(dir, pol)...)...); r.code != 5 {
			t.Errorf("state dir %s: exit %d (%s)", name, r.code, r.stderr)
		}
	}
	if got, _ := os.ReadDir(target); len(got) != 0 {
		t.Errorf("wrote through the symlinked state directory: %v", got)
	}
	if fi, _ := os.Stat(open); fi.Mode().Perm() != 0o755 {
		t.Error("non-private state directory was repaired")
	}
	// A planted symlink at the token path is refused; its target is untouched.
	sd = stateDir(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(sd, "dashboard-token")); err != nil {
		t.Fatal(err)
	}
	if r := e.run(append([]string{"serve"}, loopbackArgs(sd, pol)...)...); r.code != 5 {
		t.Errorf("symlinked token file: exit %d (%s)", r.code, r.stderr)
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep" {
		t.Error("symlink target overwritten")
	}
}

// hostMarker appears only in a fixture's executable name: refused responses
// must never contain it.
const hostMarker = "dashboardhostmarker"

// T019 / SC-001 — AP-5 against the built binary.
func TestServeAP5(t *testing.T) {
	e := newEnv(t)
	dir, _ := fixtures(t)
	marked := testfixture.CopyAs(t, dir, hostMarker)
	testfixture.Orphan(t, marked, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	pol := e.writePolicy("version = 1\n")
	s := e.serve(loopbackArgs(stateDir(t), pol)...)
	tok := s.token()
	sc := s.login()
	csrf := s.sessionCSRF(sc)

	refusals := map[string]struct {
		r    hreq
		want int
	}{
		"no session":            {hreq{path: "/"}, 401},
		"no session process":    {hreq{path: "/process/1-1"}, 401},
		"cookie outside prefix": {hreq{path: "/", cookies: []*http.Cookie{sc}}, 401},
		"forged session":        {hreq{path: "/", cookies: []*http.Cookie{{Name: "agent_reaper_session", Value: "forged"}}}, 401},
		"bad host":              {hreq{path: "/", host: "evil.example"}, 421},
		"bad host with session": {hreq{path: under(sc, "/"), host: "evil.example:80", cookies: []*http.Cookie{sc}}, 421},
		"rebinding host":        {hreq{path: "/login", host: "attacker.example:" + strings.Split(s.addr, ":")[1]}, 421},
		"cross-origin logout":   {hreq{method: "POST", path: under(sc, "/logout"), origin: "http://evil.example", form: url.Values{"csrf": {csrf}}, cookies: []*http.Cookie{sc}}, 403},
		"logout no origin":      {hreq{method: "POST", path: under(sc, "/logout"), form: url.Values{"csrf": {csrf}}, cookies: []*http.Cookie{sc}}, 403},
		"logout no csrf":        {hreq{method: "POST", path: under(sc, "/logout"), origin: s.origin(), cookies: []*http.Cookie{sc}}, 403},
		"logout wrong csrf":     {hreq{method: "POST", path: under(sc, "/logout"), origin: s.origin(), form: url.Values{"csrf": {"x" + csrf}}, cookies: []*http.Cookie{sc}}, 403},
	}
	lcsrf, lc := s.loginForm()
	refusals["cross-origin login"] = struct {
		r    hreq
		want int
	}{hreq{method: "POST", path: "/login", origin: "http://evil.example", form: url.Values{"csrf": {lcsrf}, "token": {tok}}, cookies: []*http.Cookie{lc}}, 403}
	_, lc2 := s.loginForm()
	refusals["login no csrf"] = struct {
		r    hreq
		want int
	}{hreq{method: "POST", path: "/login", origin: s.origin(), form: url.Values{"token": {tok}}, cookies: []*http.Cookie{lc2}}, 403}
	lcsrf3, lc3 := s.loginForm()
	refusals["login wrong csrf"] = struct {
		r    hreq
		want int
	}{hreq{method: "POST", path: "/login", origin: s.origin(), form: url.Values{"csrf": {lcsrf3 + "x"}, "token": {tok}}, cookies: []*http.Cookie{lc3}}, 403}

	for name, c := range refusals {
		r := s.do(c.r)
		if r.code != c.want {
			t.Errorf("%s: %d, want %d", name, r.code, c.want)
		}
		if strings.Contains(r.body, hostMarker) || strings.Contains(r.body, tok) || r.cookie("agent_reaper_session") != nil {
			t.Errorf("%s: refused response carries host data, the token or a session", name)
		}
	}
	// T044: the new routes refuse without a session, and every response,
	// refused or not, carries the security headers.
	pfx := strings.TrimSuffix(sc.Path, "/")
	for _, p := range []string{pfx + "/status", pfx + "/audit", pfx + "/audit?page=2"} {
		if r := s.do(hreq{path: p}); r.code != 401 || strings.Contains(r.body, hostMarker) {
			t.Errorf("%s without a session: %d", p, r.code)
		}
		if r := s.do(hreq{path: p, host: "evil.example"}); r.code != 421 {
			t.Errorf("%s with a foreign Host: %d", p, r.code)
		}
	}
	for _, r := range []hreq{{path: "/login"}, {path: "/static/style.css"}, {path: "/"}, {path: pfx + "/", cookies: []*http.Cookie{sc}},
		{path: pfx + "/status", cookies: []*http.Cookie{sc}}, {path: pfx + "/audit", cookies: []*http.Cookie{sc}},
		{path: pfx + "/nope", cookies: []*http.Cookie{sc}}, {path: "/", host: "evil.example"}, {method: "PUT", path: "/"}} {
		resp := s.do(r)
		if !strings.Contains(resp.header.Get("Content-Security-Policy"), "default-src 'none'") || resp.header.Get("X-Frame-Options") != "DENY" ||
			resp.header.Get("Cache-Control") != "no-store" || resp.header.Get("Referrer-Policy") != "no-referrer" || resp.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s (%d): security headers missing", r.method, r.path, resp.code)
		}
	}
	// The refused logouts did not end the session.
	if r := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}}); r.code != 200 || !strings.Contains(r.body, hostMarker) {
		t.Errorf("session lost after refused logouts, or fixture not shown: %d", r.code)
	}
}

// T020 / SC-003 — the token works once; restart replaces it; logout ends the
// session; the token is never printed.
func TestServeTokenOnce(t *testing.T) {
	e := newEnv(t)
	pol := e.writePolicy("version = 1\n")
	sd := stateDir(t)
	s := e.serve(loopbackArgs(sd, pol)...)
	tok := s.token()
	if strings.Contains(s.stdout.String(), tok) || strings.Contains(s.stderr.String(), tok) {
		t.Fatal("the token was printed")
	}
	if !strings.Contains(s.stdout.String(), "login token file: ") || !strings.Contains(s.stdout.String(), "/dashboard-token\n") {
		t.Errorf("token path not printed: %s", s.stdout.String())
	}
	fi, err := os.Lstat(s.tokenPath)
	if err != nil || fi.Mode() != 0o600 {
		t.Fatalf("token file mode: %v %v", fi.Mode(), err)
	}

	csrf, lc := s.loginForm()
	r := s.do(hreq{method: "POST", path: "/login", origin: s.origin(), form: url.Values{"csrf": {csrf}, "token": {tok}}, cookies: []*http.Cookie{lc}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("login: %d", r.code)
	}
	var raw string
	for _, v := range r.header.Values("Set-Cookie") {
		if strings.HasPrefix(v, "agent_reaper_session=") {
			raw = v
		}
	}
	if !strings.Contains(raw, "HttpOnly") || !strings.Contains(raw, "SameSite=Strict") || strings.Contains(raw, "Domain") || strings.Contains(raw, "Max-Age") {
		t.Errorf("session cookie attributes: %q", raw)
	}
	sc := r.cookie("agent_reaper_session")
	if r := s.tryLogin(tok); r.code != http.StatusUnauthorized || r.cookie("agent_reaper_session") != nil {
		t.Errorf("token reused: %d", r.code)
	}
	csrfS := s.sessionCSRF(sc)
	if r := s.logout(sc, csrfS); r.code != http.StatusSeeOther {
		t.Errorf("logout: %d", r.code)
	}
	if r := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}}); r.code != http.StatusUnauthorized {
		t.Errorf("session survived logout: %d", r.code)
	}
	if code := s.stop(); code != 0 {
		t.Errorf("interrupt: exit %d", code)
	}

	// Restart: a new token replaces the old one; the old one fails.
	s2 := e.serve(loopbackArgs(sd, pol)...)
	tok2 := s2.token()
	if tok2 == tok {
		t.Fatal("restart did not replace the token")
	}
	if r := s2.tryLogin(tok); r.code != http.StatusUnauthorized {
		t.Errorf("old token accepted after restart: %d", r.code)
	}
	if r := s2.tryLogin(tok2); r.code != http.StatusSeeOther {
		t.Errorf("new token refused: %d", r.code)
	}
}

// T021 / SC-004, FR-021…FR-023 — read-only: only the token file (and the
// state directory and lock when new) appear; page and authentication
// requests succeed while another holder keeps the state lock; fixtures get
// no signal; interrupt exits 0 and deletes nothing.
func TestServeReadOnly(t *testing.T) {
	e := newEnv(t)
	logs := t.TempDir()
	_, fx := fixtures(t)
	f := testfixture.OrphanWith(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "log-signals", []string{"--siglog=" + filepath.Join(logs, "f.log")})
	pol := e.writePolicy("version = 1\n")
	sd := stateDir(t)
	sentinel := t.TempDir()
	if err := os.WriteFile(filepath.Join(sentinel, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	beforeState, beforeHome, beforeSentinel := stateSnapshot(t, sd), tree(t, e.home), tree(t, sentinel)

	s := e.serve(loopbackArgs(sd, pol)...)
	d, err := state.Open(sd, false)
	if err != nil {
		t.Fatal(err)
	}
	held, err := d.Lock() // held for the whole session by this test
	if err != nil {
		t.Fatalf("lock after start: %v (serve must not keep the lock)", err)
	}
	sc := s.login()
	inv := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
	if inv.code != 200 {
		t.Fatalf("inventory with the lock held: %d", inv.code)
	}
	ref := processRef(t, inv.body, f.PID)
	if r := s.do(hreq{path: under(sc, "/process/"+ref), cookies: []*http.Cookie{sc}}); r.code != 200 {
		t.Fatalf("explanation with the lock held: %d", r.code)
	}
	// T044: status and audit read the state directory without the lock.
	for _, p := range []string{"/status", "/audit"} {
		if r := s.do(hreq{path: under(sc, p), cookies: []*http.Cookie{sc}}); r.code != 200 {
			t.Fatalf("%s with the lock held: %d", p, r.code)
		}
	}
	if r := s.logout(sc, s.sessionCSRF(sc)); r.code != http.StatusSeeOther {
		t.Fatalf("logout with the lock held: %d", r.code)
	}
	if _, err := d.Lock(); !errors.Is(err, state.ErrBusy) {
		t.Fatalf("the test's lock was not held throughout: %v", err)
	}
	held.Release()
	if code := s.stop(); code != 0 {
		t.Fatalf("interrupt: exit %d (%s)", code, s.stderr.String())
	}

	after := stateSnapshot(t, sd)
	for k := range after {
		if _, ok := beforeState[k]; !ok && k != "dashboard-token" && k != "lock" {
			t.Errorf("unexpected state entry %q", k)
		}
	}
	for k, v := range beforeState {
		if after[k] != v && k != "." {
			t.Errorf("state entry %q changed or deleted", k)
		}
	}
	if _, ok := after["dashboard-token"]; !ok {
		t.Error("token file missing after stop (it must not be deleted)")
	}
	if tree(t, e.home) != beforeHome || tree(t, sentinel) != beforeSentinel {
		t.Error("files changed outside the state directory")
	}
	if !f.Alive() {
		t.Error("fixture disturbed")
	}
	assertNoSignals(t, map[string]string{"f": filepath.Join(logs, "f.log")})

	// Default state location: only the private state directory (with any
	// missing parents), its lock and the token file appear under HOME.
	s2 := e.serve("--listen", "127.0.0.1:0", "--policy", pol)
	s2.stop()
	defDir := filepath.Dir(s2.tokenPath)
	if !strings.HasPrefix(defDir, e.home+"/") {
		t.Fatalf("default state directory %q is not under HOME", defDir)
	}
	for _, p := range diffLines(beforeHome, tree(t, e.home)) {
		ancestor := p == defDir || strings.HasPrefix(defDir, p+"/")
		if !ancestor && p != filepath.Join(defDir, "dashboard-token") && p != filepath.Join(defDir, "lock") {
			t.Errorf("default location: unexpected new path %s", p)
		}
	}
}

// pathOf returns the path of a tree() line ("<path> <mode> <mtime>"; the
// path may contain spaces).
func pathOf(line string) string {
	f := strings.Fields(line)
	if len(f) < 3 {
		return line
	}
	return strings.Join(f[:len(f)-2], " ")
}

// diffLines lists paths present in after but not in before.
func diffLines(before, after string) []string {
	seen := map[string]bool{}
	for _, l := range strings.Split(before, "\n") {
		seen[pathOf(l)] = true
	}
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if l != "" && !seen[pathOf(l)] {
			out = append(out, pathOf(l))
		}
	}
	return out
}

var refPattern = regexp.MustCompile(`href="/s/[A-Za-z0-9_-]{43}/process/(\d+)-(\d+)"`)

// processRef finds the /process/ reference of pid on the inventory page.
func processRef(t *testing.T, body string, pid int) string {
	t.Helper()
	for _, m := range refPattern.FindAllStringSubmatch(body, -1) {
		if m[1] == strconv.Itoa(pid) {
			return m[1] + "-" + m[2]
		}
	}
	t.Fatalf("no process link for pid %d", pid)
	return ""
}

// row returns the inventory row of pid as attribute → value, plus the reason
// and evidence cells (HTML-unescaped).
func row(t *testing.T, body string, pid int) map[string]string {
	t.Helper()
	re := regexp.MustCompile(`(?s)<tr id="p-` + strconv.Itoa(pid) + `"([^>]*)>(.*?)</tr>`)
	m := re.FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	out := map[string]string{}
	for _, a := range regexp.MustCompile(`data-([a-z]+)="([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		out[a[1]] = html.UnescapeString(a[2])
	}
	// Cells add what the attributes do not carry (reason, evidence, ...).
	for _, c := range regexp.MustCompile(`(?s)<td class="([a-z]+)">(.*?)</td>`).FindAllStringSubmatch(m[2], -1) {
		if _, ok := out[c[1]]; !ok {
			out[c[1]] = html.UnescapeString(regexp.MustCompile(`<[^>]+>`).ReplaceAllString(c[2], ""))
		}
	}
	return out
}

func evidenceCodes(p map[string]any) string {
	var codes []string
	for _, ev := range p["evidence"].([]any) {
		codes = append(codes, ev.(map[string]any)["code"].(string))
	}
	return strings.Join(codes, " ")
}

func protectionClass(p map[string]any) string {
	if pr, ok := p["protection"].(map[string]any); ok {
		return pr["class"].(string)
	}
	return ""
}

var collectedAt = regexp.MustCompile(`<time class="collected" datetime="([^"]+)"`)

// T024 / SC-006, SC-008, FR-040, FR-044 — the inventory page shows what
// `scan --json` shows for the same fixtures, with its collection time.
func TestDashboardInventoryMatchesScan(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	tmux := testfixture.CopyAs(t, dir, "tmux")
	orphan := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	mux := testfixture.Orphan(t, tmux, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	secretArgv := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep", "--token="+secret)
	pol := e.writePolicy("version = 1\n[classify]\ngrace_period = \"1h\"\n")
	s := e.serve(loopbackArgs(stateDir(t), pol)...)
	sc := s.login()
	page := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
	if page.code != 200 {
		t.Fatalf("inventory: %d", page.code)
	}
	sr := e.run("scan", "--json", "--policy", pol)
	if sr.code != 0 {
		t.Fatalf("scan: %d %s", sr.code, sr.stderr)
	}
	d := validateScan(t, sr.stdout)
	for name, f := range map[string]*testfixture.Fixture{"orphan": orphan, "mux": mux, "secret-argv": secretArgv} {
		want := find(d, f.PID)
		got := row(t, page.body, f.PID)
		if want == nil || got == nil {
			t.Errorf("%s: in scan %v, on page %v", name, want != nil, got != nil)
			continue
		}
		for field, w := range map[string]string{
			"verdict": want["verdict"].(string), "harness": want["harness"].(string), "role": want["role"].(string),
			"protection": protectionClass(want), "user": want["user"].(string), "reason": want["reason"].(string),
			"evidence": evidenceCodes(want), "lineage": want["lineage"].(string),
		} {
			if got[field] != w {
				t.Errorf("%s %s: page %q, scan %q", name, field, got[field], w)
			}
		}
	}
	if strings.Contains(page.body, secret) {
		t.Error("planted secret shown on the inventory page")
	}
	m := collectedAt.FindStringSubmatch(page.body)
	if m == nil {
		t.Fatal("inventory page does not state its collection time")
	}
	if ts, err := time.Parse(time.RFC3339Nano, m[1]); err != nil || time.Since(ts) > time.Minute {
		t.Errorf("collection time %q: %v", m[1], err)
	}
}

// T025 / FR-041, FR-045 — the explanation page matches `explain --json`;
// unknown references give 404; a gone process says so.
func TestDashboardExplain(t *testing.T) {
	e := newEnv(t)
	dir, fx := fixtures(t)
	claude := testfixture.CopyAs(t, dir, "claude")
	_, attached := testfixture.ParentWithChild(t, claude, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	gone := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	pol := e.writePolicy("version = 1\n")
	s := e.serve(loopbackArgs(stateDir(t), pol)...)
	sc := s.login()
	inv := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
	ref := processRef(t, inv.body, attached.PID)
	goneRef := processRef(t, inv.body, gone.PID)

	page := s.do(hreq{path: under(sc, "/process/"+ref), cookies: []*http.Cookie{sc}})
	er := e.run("explain", itoa(attached.PID), "--json", "--policy", pol)
	if page.code != 200 || er.code != 0 {
		t.Fatalf("explanation %d, explain %d %s", page.code, er.code, er.stderr)
	}
	var doc struct {
		Process     map[string]any   `json:"process"`
		Ancestry    []map[string]any `json:"ancestry"`
		EnvKeyCount int              `json:"env_key_count"`
	}
	if err := json.Unmarshal([]byte(er.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	got := row(t, page.body, attached.PID)
	if got == nil {
		t.Fatal("explanation page has no process summary")
	}
	for field, w := range map[string]string{
		"verdict": doc.Process["verdict"].(string), "harness": doc.Process["harness"].(string),
		"reason": doc.Process["reason"].(string), "evidence": evidenceCodes(doc.Process),
		"protection": protectionClass(doc.Process), "envkeys": strconv.Itoa(doc.EnvKeyCount),
	} {
		if got[field] != w {
			t.Errorf("%s: page %q, explain %q", field, got[field], w)
		}
	}
	for _, a := range doc.Ancestry {
		if !strings.Contains(page.body, `<li data-pid="`+strconv.Itoa(int(a["pid"].(float64)))+`"`) {
			t.Errorf("ancestor %v missing", a["pid"])
		}
	}

	for _, bad := range []string{"/process/999999999-1", "/process/abc", "/process/", "/process/1-2-3", "/process/" + ref + "x",
		"/process/" + strings.Split(ref, "-")[0] + "-1", "/process/../static/style.css"} {
		if r := s.do(hreq{path: under(sc, bad), cookies: []*http.Cookie{sc}}); r.code != 404 {
			t.Errorf("%s: %d", bad, r.code)
		}
	}
	gone.StopTree(t)
	waitGone(t, gone)
	time.Sleep(6 * time.Second) // past the 5 s reuse window
	r := s.do(hreq{path: under(sc, "/process/"+goneRef), cookies: []*http.Cookie{sc}})
	if r.code != 404 || !strings.Contains(r.body, "gone") {
		t.Errorf("gone process: %d %q", r.code, r.body)
	}
}

// T026 / SC-005, FR-030…FR-033 — planted secrets and the token appear in no
// page, header or output; error bodies and stderr echo no request data.
func TestDashboardRedaction(t *testing.T) {
	e := newEnv(t)
	const ghp = "ghp_" + "Rd4Sh6Bd8Fn0Gm2Hk4Jl6Zx8Cv0Bn2Mq4Wt"
	secretDir := filepath.Join(t.TempDir(), "bin-"+ghp)
	if err := os.Mkdir(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fx := testfixture.CopyAs(t, secretDir, "fixture")
	const urlPass = "urlpw" + "Zq81Xk"
	const envVal = "envval" + "Pq62Lm"
	f := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1", "OPENAI_API_KEY="+envVal), "sleep",
		"--token="+secret, "Bearer "+secret, "https://user:"+urlPass+"@example.com/repo")
	pol := e.writePolicy("version = 1\n")
	s := e.serve(loopbackArgs(stateDir(t), pol)...)
	tok := s.token()
	sc := s.login()
	inv := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
	ref := processRef(t, inv.body, f.PID)
	const reqMark = "requestmarker" + "Yt5"
	responses := map[string]hresp{
		"inventory": inv,
		"process":   s.do(hreq{path: under(sc, "/process/"+ref), cookies: []*http.Cookie{sc}}),
		"status":    s.do(hreq{path: under(sc, "/status"), cookies: []*http.Cookie{sc}}),
		"audit":     s.do(hreq{path: under(sc, "/audit"), cookies: []*http.Cookie{sc}}),
		"audit 400": s.do(hreq{path: under(sc, "/audit?page="+reqMark), cookies: []*http.Cookie{sc}}),
		"login":     s.do(hreq{path: "/login"}),
		"static":    s.do(hreq{path: "/static/style.css"}),
		"404":       s.do(hreq{path: under(sc, "/"+reqMark+"?q="+reqMark), cookies: []*http.Cookie{sc}}),
		"404 ref":   s.do(hreq{path: under(sc, "/process/"+reqMark), cookies: []*http.Cookie{sc}}),
		"401":       s.do(hreq{path: "/" + reqMark, header: map[string]string{"X-Probe": reqMark}}),
		"421":       s.do(hreq{path: "/" + reqMark, host: reqMark + ".example"}),
		"403":       s.do(hreq{method: "POST", path: "/login", origin: "http://" + reqMark, form: url.Values{"token": {reqMark}}}),
		"405":       s.do(hreq{method: "PUT", path: "/" + reqMark}),
		"bad token": s.tryLogin(reqMark),
		"413":       s.do(hreq{method: "POST", path: "/login", origin: s.origin(), form: url.Values{"token": {strings.Repeat(reqMark, 400)}}}),
	}
	planted := map[string]string{"argv secret": secret, "exe path secret": ghp, "url password": urlPass, "env value": envVal, "token": tok}
	for name, r := range responses {
		hdr := fmt.Sprint(r.header)
		for what, v := range planted {
			if strings.Contains(r.body, v) || strings.Contains(hdr, v) {
				t.Errorf("%s: %s leaked", name, what)
			}
		}
		if r.code >= 400 && strings.Contains(r.body, reqMark) {
			t.Errorf("%s (%d): error body echoes request data", name, r.code)
		}
	}
	if responses["process"].code != 200 || !strings.Contains(responses["process"].body, "[REDACTED]") {
		t.Errorf("process page: %d, redaction marker missing", responses["process"].code)
	}
	s.stop()
	for what, v := range planted {
		if strings.Contains(s.stdout.String(), v) || strings.Contains(s.stderr.String(), v) {
			t.Errorf("serve output leaks the %s", what)
		}
	}
	if strings.Contains(s.stderr.String(), reqMark) {
		t.Error("serve output echoes request data")
	}
}

// T030 / SC-007 — 50 concurrent page loads share one collection and each
// returns within 10 s.
func TestDashboardConcurrentLoads(t *testing.T) {
	e := newEnv(t)
	pol := e.writePolicy("version = 1\n")
	s := e.serve(loopbackArgs(stateDir(t), pol)...)
	sc := s.login()
	type res struct {
		code int
		at   string
		took time.Duration
	}
	out := make([]res, 50)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range out {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			t0 := time.Now()
			r := s.do(hreq{path: under(sc, "/"), cookies: []*http.Cookie{sc}})
			at := ""
			if m := collectedAt.FindStringSubmatch(r.body); m != nil {
				at = m[1]
			}
			out[i] = res{r.code, at, time.Since(t0)}
		}(i)
	}
	close(start)
	wg.Wait()
	times := map[string]int{}
	for i, r := range out {
		if r.code != 200 || r.took > 10*time.Second {
			t.Errorf("load %d: %d in %v", i, r.code, r.took)
		}
		times[r.at]++
	}
	if len(times) != 1 {
		t.Errorf("50 concurrent loads saw %d different collections: %v", len(times), times)
	}
}

var (
	subjectRow = regexp.MustCompile(`<tr data-subject="([^"]+)" data-state="([^"]*)"`)
	historyDL  = regexp.MustCompile(`<dl class="history" data-available="(true|false)" data-records="(\d+)"`)
	auditRow   = regexp.MustCompile(`<tr data-seq="(\d+)" data-type="([^"]+)"`)
)

// T032 / SC-006, SC-008, FR-042 — the status page shows what `status --json`
// shows for a recorded-history state directory, which it leaves unchanged.
func TestDashboardStatusMatchesCLI(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n")
	if r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol); r.code != 0 {
		t.Fatalf("seed watch: %d %s", r.code, r.stderr)
	}
	before := stateSnapshot(t, sd)
	s := e.serve(loopbackArgs(sd, pol)...)
	sc := s.login()
	page := s.do(hreq{path: under(sc, "/status"), cookies: []*http.Cookie{sc}})
	cli := e.run("status", "--json", "--state-dir", sd, "--policy", pol)
	if page.code != 200 || cli.code != 0 {
		t.Fatalf("status page %d, status --json %d %s", page.code, cli.code, cli.stderr)
	}
	d := parseStatus(t, cli.stdout)
	h := historyDL.FindStringSubmatch(page.body)
	if h == nil || h[1] != strconv.FormatBool(d.History.Available) || h[2] != strconv.Itoa(d.History.Records) {
		t.Errorf("history: page %v, cli available=%v records=%d", h, d.History.Available, d.History.Records)
	}
	got := map[string]string{}
	for _, m := range subjectRow.FindAllStringSubmatch(page.body, -1) {
		got[html.UnescapeString(m[1])] = m[2]
	}
	for subj, st := range d.States {
		if _, ok := got[subj]; !ok && !strings.HasPrefix(subj, "agent:") {
			t.Errorf("subject %s missing from the page", subj)
		}
		// Unknown or unavailable values must read the same (never "ok").
		if state, _ := st["state"].(string); state == "unknown" && got[subj] != "unknown" && !strings.HasPrefix(subj, "agent:") {
			t.Errorf("subject %s: page %q, cli unknown", subj, got[subj])
		}
	}
	if collectedAt.FindStringSubmatch(page.body) == nil {
		t.Error("status page does not state its collection time")
	}
	s.stop()
	after := stateSnapshot(t, sd)
	for k, v := range before {
		if after[k] != v && k != "." {
			t.Errorf("state entry %q changed", k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok && k != "dashboard-token" {
			t.Errorf("unexpected state entry %q", k)
		}
	}
}

// T033 / FR-042, FR-006 — no history yet; a configured loopback probe gives
// the same result as `status`, and the page makes no other request.
func TestDashboardStatusNoHistory(t *testing.T) {
	e := newEnv(t)
	f := newProbeFixture(t)
	pol := e.writePolicy(fmt.Sprintf("version = 1\n[monitor.openclaw]\nhealth_url = %q\ntimeout = \"500ms\"\n", "http://"+f.addr+"/healthz"))
	sd := stateDir(t)
	s := e.serve(loopbackArgs(sd, pol)...)
	sc := s.login()
	page := s.do(hreq{path: under(sc, "/status"), cookies: []*http.Cookie{sc}})
	if page.code != 200 {
		t.Fatalf("status page: %d", page.code)
	}
	if !strings.Contains(page.body, "no history recorded") || !strings.Contains(page.body, "insufficient history") {
		t.Error("an empty state directory is not shown as no history / insufficient history")
	}
	m := regexp.MustCompile(`<p class="probe" data-outcome="([^"]+)" data-status="(\d+)"`).FindStringSubmatch(page.body)
	if m == nil || m[1] != "ok" || m[2] != "200" {
		t.Errorf("probe on the page: %v", m)
	}
	if strings.Contains(page.body, probeSecret) {
		t.Error("probe body shown")
	}
	n := f.requests.Load()
	if n < 1 || n > 2 {
		t.Errorf("probe fixture saw %d requests; want one per status collection", n)
	}
	var d probeDoc
	r := e.run("status", "--json", "--state-dir", sd, "--policy", pol)
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil || d.Sample.Probe == nil || d.Sample.Probe.Outcome != m[1] {
		t.Errorf("status --json probe differs: %v %+v", err, d.Sample.Probe)
	}
}

// T036 / FR-043, FR-046 — the audit page matches `audit --json`, newest
// first; an incomplete final line is shown as possibly in progress, a
// complete invalid line as damage; invalid page numbers give 400.
func TestDashboardAuditMatchesCLI(t *testing.T) {
	if !darwin() {
		t.Skip("orphan-candidate fixtures (needed for plans) are verified on macOS")
	}
	e := newEnv(t)
	_, fx := fixtures(t)
	orphan := testfixture.Orphan(t, fx, testfixture.CleanEnv("CLAUDECODE=1"), "sleep")
	waitPastGrace(5 * time.Second)
	sd := stateDir(t)
	pol := e.writePolicy(cleanupPolicy("[cleanup.category.orphans]\nmode = \"plan\"\n"))
	for i := 0; i < 2; i++ {
		if r := e.run("plan", "--json", "--policy", pol, "--state-dir", sd, "--only", pidList(orphan)); r.code != 0 {
			t.Fatalf("plan: %d %s", r.code, r.stderr)
		}
	}
	s := e.serve(loopbackArgs(sd, pol)...)
	sc := s.login()
	page := s.do(hreq{path: under(sc, "/audit"), cookies: []*http.Cookie{sc}})
	cli := e.run("audit", "--json", "--state-dir", sd)
	var doc struct {
		Records []struct {
			Seq  int    `json:"seq"`
			Type string `json:"type"`
		} `json:"records"`
	}
	if err := json.Unmarshal([]byte(cli.stdout), &doc); err != nil || page.code != 200 {
		t.Fatalf("audit page %d, cli %v", page.code, err)
	}
	var want, gotRows []string
	for i := len(doc.Records) - 1; i >= 0; i-- {
		want = append(want, fmt.Sprintf("%d %s", doc.Records[i].Seq, doc.Records[i].Type))
	}
	for _, m := range auditRow.FindAllStringSubmatch(page.body, -1) {
		gotRows = append(gotRows, m[1]+" "+m[2])
	}
	if len(want) == 0 || strings.Join(gotRows, ",") != strings.Join(want, ",") {
		t.Errorf("audit rows: page %v, cli newest first %v", gotRows, want)
	}
	for _, bad := range []string{"0", "-1", "x", "1.5", "99999999999999999999"} {
		if r := s.do(hreq{path: under(sc, "/audit?page="+bad), cookies: []*http.Cookie{sc}}); r.code != 400 {
			t.Errorf("page=%s: %d", bad, r.code)
		}
	}
	// An incomplete final line: possibly in progress, not damage. (Wait out
	// the 5 s reuse window so the page reads the ledger again.)
	ledger := filepath.Join(sd, "audit.jsonl")
	lf, err := os.OpenFile(ledger, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = lf.WriteString(`{"v":1,"seq":99,"ty`)
	lf.Close()
	time.Sleep(6 * time.Second)
	page = s.do(hreq{path: under(sc, "/audit"), cookies: []*http.Cookie{sc}})
	if !strings.Contains(page.body, "possibly in progress") || strings.Contains(page.body, `class="problem"`) {
		t.Errorf("incomplete tail not shown as in progress")
	}
	// A complete invalid line: damage, reported like `audit`.
	lf, _ = os.OpenFile(ledger, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = lf.WriteString("pe\":\"x\"}\n")
	lf.Close()
	time.Sleep(6 * time.Second)
	page = s.do(hreq{path: under(sc, "/audit"), cookies: []*http.Cookie{sc}})
	if !strings.Contains(page.body, `class="problem"`) {
		t.Error("damaged ledger line not reported on the page")
	}
	if r := e.run("audit", "--json", "--state-dir", sd); !strings.Contains(r.stdout, `"problems": [`) || strings.Contains(r.stdout, `"problems": []`) {
		t.Error("audit --json does not report the damage either (fixture problem)")
	}
}

// T041 / data-model AllowedHosts.AllowHost — the tailscale serve route name
// is accepted with its HTTPS origin; other names still get 421.
func TestServeAllowHost(t *testing.T) {
	e := newEnv(t)
	pol := e.writePolicy("version = 1\n")
	s := e.serve(loopbackArgs(stateDir(t), pol, "--allow-host", "box.example.ts.net")...)
	const name = "box.example.ts.net"
	r := s.do(hreq{path: "/login", host: name})
	m := formCSRF.FindStringSubmatch(r.body)
	lc := r.cookie("agent_reaper_login")
	if r.code != 200 || m == nil || lc == nil {
		t.Fatalf("login form via %s: %d", name, r.code)
	}
	r = s.do(hreq{method: "POST", path: "/login", host: name, origin: "https://" + name, form: url.Values{"csrf": {m[1]}, "token": {s.token()}}, cookies: []*http.Cookie{lc}})
	sc := r.cookie("agent_reaper_session")
	if r.code != http.StatusSeeOther || sc == nil {
		t.Fatalf("login via %s: %d", name, r.code)
	}
	if r := s.do(hreq{path: under(sc, "/"), host: name, cookies: []*http.Cookie{sc}}); r.code != 200 {
		t.Errorf("inventory via %s: %d", name, r.code)
	}
	for _, other := range []string{"other.example.ts.net", "evil.box.example.ts.net", name + ":8443"} {
		if r := s.do(hreq{path: "/login", host: other}); r.code != http.StatusMisdirectedRequest {
			t.Errorf("Host %s: %d", other, r.code)
		}
	}
	// The HTTPS origin is required for that name; plain http is cross-origin.
	_, lc2 := s.loginForm()
	if r := s.do(hreq{method: "POST", path: "/login", host: name, origin: "http://" + name, form: url.Values{"csrf": {"x"}, "token": {"x"}}, cookies: []*http.Cookie{lc2}}); r.code != http.StatusForbidden {
		t.Errorf("http origin for %s: %d", name, r.code)
	}
	for _, bad := range []string{"*.ts.net", "100.101.102.103", "localhost", "BAD_NAME.ts.net"} {
		if r := e.run("serve", "--listen", "127.0.0.1:0", "--allow-host", bad, "--policy", pol); r.code != 2 {
			t.Errorf("--allow-host %q: exit %d", bad, r.code)
		}
	}
}
