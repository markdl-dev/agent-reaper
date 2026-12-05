package dashboard

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Cookie names (contracts/serve.md Cookies).
const (
	loginCookie   = "agent_reaper_login"
	sessionCookie = "agent_reaper_session"
)

// maxBody bounds request bodies and maxHeader the request line plus headers
// (FR-052; research R8). Both are enforced here, so the refusals carry the
// security headers.
const (
	maxBody   = 4 << 10
	maxHeader = 16 << 10
)

// headerSize is the size of the request line and headers as parsed (values
// without the whitespace net/http trims); raw request heads are bounded by
// net/http's MaxHeaderBytes backstop (server.go; DR-020).
func headerSize(r *http.Request) int {
	n := len(r.Method) + len(r.RequestURI) + len(r.Proto) + 4 + len(r.Host) + 8
	for k, vs := range r.Header {
		for _, v := range vs {
			n += len(k) + len(v) + 4
		}
	}
	return n
}

// securityHeaders go on every response, refusals included (FR-051;
// research R6).
var securityHeaders = map[string]string{
	"Content-Security-Policy":      "default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'",
	"X-Content-Type-Options":       "nosniff",
	"Referrer-Policy":              "no-referrer",
	"X-Frame-Options":              "DENY",
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Resource-Policy": "same-origin",
	"Cache-Control":                "no-store",
	"Permissions-Policy": "accelerometer=(), autoplay=(), camera=(), clipboard-read=(), clipboard-write=(), " +
		"display-capture=(), fullscreen=(), geolocation=(), gyroscope=(), magnetometer=(), microphone=(), " +
		"midi=(), payment=(), publickey-credentials-get=(), screen-wake-lock=(), serial=(), usb=(), xr-spatial-tracking=()",
}

// plain writes a short fixed text response. Refusal bodies never echo
// request data (FR-032).
func plain(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(msg + "\n"))
}

// ServeHTTP is the whole request path, in this order (research R5;
// contracts/serve.md): security headers; request limits; Host check (421);
// method rules (405); for POST the Origin check then the CSRF check (403);
// the session check for everything except the login form, login submission
// and stylesheet (401 with the login page); then the handler, or 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	for k, v := range securityHeaders {
		h.Set(k, v)
	}
	// Absolute-form ("GET http://host/") and asterisk-form targets carry a
	// second host name or none; only origin-form paths are served.
	if !strings.HasPrefix(r.RequestURI, "/") {
		plain(w, http.StatusBadRequest, "bad request")
		return
	}
	if headerSize(r) > maxHeader {
		plain(w, http.StatusRequestHeaderFieldsTooLarge, "request headers too large")
		return
	}
	if r.ContentLength > maxBody {
		plain(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	// Read the whole (bounded) body now, whatever the method or content type,
	// so an oversized body is refused even when no handler would read it.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			plain(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		plain(w, http.StatusBadRequest, "bad request")
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))

	// Host first: a DNS-rebinding page gets nothing, not even a route.
	origin, ok := s.hosts.Origin(r.Host)
	if !ok {
		plain(w, http.StatusMisdirectedRequest, "misdirected request")
		return
	}

	rt, prefix, known := s.route(r.URL.Path)
	allowed := []string{http.MethodGet, http.MethodHead}
	if known {
		allowed = rt.methods
	}
	if !contains(allowed, r.Method) {
		h.Set("Allow", strings.Join(allowed, ", "))
		plain(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	if r.Method == http.MethodPost {
		if r.Header.Get("Origin") != origin {
			plain(w, http.StatusForbidden, "forbidden: cross-origin request")
			return
		}
		if err := r.ParseForm(); err != nil {
			plain(w, http.StatusBadRequest, "bad request")
			return
		}
		if !s.checkCSRF(r, prefix) {
			plain(w, http.StatusForbidden, "forbidden: missing or invalid form token")
			return
		}
	}

	sid := ""
	if c, err := r.Cookie(sessionCookie); err == nil {
		sid = c.Value
	}
	sess, authed := s.auth.Session(sid)
	// A session counts only under its own secret prefix (DR-021).
	authed = authed && prefix != "" && equalSecret(prefix, sess.Prefix)
	if !(known && rt.public) && !authed {
		s.loginPage(w, http.StatusUnauthorized, "Log in to continue.")
		return
	}
	if !known {
		s.notFound(w, sess)
		return
	}
	rt.handle(w, r, sid, sess)
}

// checkCSRF validates the form token of a POST (FR-018; research R5b): the
// login form's double-submit nonce, which is spent by the attempt whatever
// its result, or the session's CSRF token for logout under the session's own
// prefix. A logout without a valid session there cannot pass (403).
func (s *Server) checkCSRF(r *http.Request, prefix string) bool {
	field := r.PostForm.Get("csrf")
	if r.URL.Path == "/login" {
		c, err := r.Cookie(loginCookie)
		if err != nil {
			return false
		}
		live := s.auth.ConsumeNonce(c.Value)
		return live && field != "" && equalSecret(c.Value, field)
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil || prefix == "" {
		return false
	}
	sess, ok := s.auth.Session(c.Value)
	return ok && equalSecret(prefix, sess.Prefix) && s.auth.CheckCSRF(c.Value, field)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
