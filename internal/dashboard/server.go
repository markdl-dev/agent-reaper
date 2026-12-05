package dashboard

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Server limits (FR-052; research R8; DR-020). The guard limits the request
// line and headers, as parsed, to 16 KiB and answers 431 with the security
// headers. MaxHeaderBytes is net/http's raw backstop: a request head over
// 64 KiB plus its 4 KiB allowance (68 KiB raw) never reaches the guard and is
// answered by net/http's own fixed 431, without the dashboard's headers.
const (
	readHeaderTimeout = 5 * time.Second
	readTimeout       = 10 * time.Second
	writeTimeout      = 30 * time.Second
	idleTimeout       = 60 * time.Second
	maxHeaderBytes    = 64 << 10
	shutdownTimeout   = 5 * time.Second
)

// Config is everything `serve` needs; the CLI validates the inputs.
type Config struct {
	Listen     ListenAddress
	AllowHosts []string   // validated with ValidateAllowHost
	State      *state.Dir // validated private state directory
	// Collect takes one process collection and classifies it (the scan
	// path); it must honour ctx.
	Collect func(context.Context) (*classify.Result, error)
	// Status takes one read-only monitoring sample with the recorded history
	// (the status path; it never takes the state lock). Nil: page unavailable.
	Status func(context.Context) monitor.View
	// ReadAudit reads the audit ledger (read-only, no lock). Nil: page
	// unavailable.
	ReadAudit func() (*audit.Log, error)
	// Home shortens home-directory paths in rendered status text.
	Home      string
	Now       func() time.Time
	LockRetry time.Duration
}

// route is one entry of the route table.
type route struct {
	methods []string
	public  bool // reachable without a session (login form, login, stylesheet)
	handle  func(w http.ResponseWriter, r *http.Request, sid string, s Session)
}

// Server is the dashboard's HTTP handler.
type Server struct {
	auth   *Auth
	listen ListenAddress
	allow  []string
	hosts  Hosts
	now    func() time.Time
	pages  map[string]*template.Template
	inv    *cache[*inventory]
	st     *cache[*statusData]
	au     *cache[*auditData]
	// auditBusy is set while a ledger read runs; blocking file I/O cannot be
	// cancelled, so at most one read is ever outstanding.
	auditBusy atomic.Bool
}

func newServer(base context.Context, cfg Config, auth *Auth) (*Server, error) {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	pages, err := parsePages()
	if err != nil {
		return nil, err
	}
	s := &Server{auth: auth, allow: cfg.AllowHosts, now: now, pages: pages}
	s.setListen(cfg.Listen)
	s.inv = newCache(base, reuseWindow, collectionLimit, now, func(ctx context.Context) (*inventory, error) {
		return collectInventory(ctx, cfg.Collect)
	})
	s.st = newCache(base, reuseWindow, collectionLimit, now, func(ctx context.Context) (*statusData, error) {
		return collectStatus(ctx, cfg.Status, cfg.Home)
	})
	s.au = newCache(base, reuseWindow, collectionLimit, now, func(ctx context.Context) (*auditData, error) {
		return s.readAuditBounded(ctx, cfg.ReadAudit)
	})
	return s, nil
}

// readAuditBounded runs the ledger read raced against ctx (the collection
// limit), so a read stuck on slow storage cannot hold the shared collection
// in flight forever. While an earlier read is still outstanding no new one
// is started; the page then says the ledger is unavailable.
func (s *Server) readAuditBounded(ctx context.Context, read func() (*audit.Log, error)) (*auditData, error) {
	if !s.auditBusy.CompareAndSwap(false, true) {
		return nil, errors.New("an earlier read of the audit ledger has not finished yet")
	}
	type result struct {
		d   *auditData
		err error
	}
	ch := make(chan result, 1)
	go func() {
		d, err := collectAudit(read)
		s.auditBusy.Store(false)
		ch <- result{d, err}
	}()
	select {
	case r := <-ch:
		return r.d, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("reading the audit ledger did not finish in time (%v)", ctx.Err())
	}
}

// setListen records the bound address; allowed hosts follow the bound port.
func (s *Server) setListen(a ListenAddress) {
	s.listen = a
	s.hosts = AllowedHosts(a, s.allow)
}

// splitPrefix splits "/s/<prefix>/<rest>" into the session prefix and
// "/<rest>". Authenticated pages live only under a session's secret prefix,
// because browsers send cookies to every port of a host name: scoping the
// session cookie to that path keeps it from sibling services (DR-021).
func splitPrefix(path string) (prefix, rest string, ok bool) {
	tail, found := strings.CutPrefix(path, "/s/")
	if !found {
		return "", "", false
	}
	prefix, rest, found = strings.Cut(tail, "/")
	if !found || len(prefix) != 43 {
		return "", "", false
	}
	return prefix, "/" + rest, true
}

// route returns the route for a path and the session prefix it is under
// ("" for the public login form, login and stylesheet). Only exact paths
// exist (plus process/), so "../" or any other path never reaches a file.
func (s *Server) route(path string) (route, string, bool) {
	get := []string{http.MethodGet, http.MethodHead}
	post := []string{http.MethodPost}
	switch path {
	case "/login":
		return route{methods: []string{http.MethodGet, http.MethodHead, http.MethodPost}, public: true, handle: s.login}, "", true
	case "/static/style.css":
		return route{methods: get, public: true, handle: s.stylesheet}, "", true
	case "/":
		// No session cookie is ever sent here (it is scoped to the prefix),
		// so this is always the login page (401).
		return route{methods: get, handle: s.inventoryPage}, "", true
	}
	prefix, rest, ok := splitPrefix(path)
	if !ok {
		return route{}, "", false
	}
	switch {
	case rest == "/":
		return route{methods: get, handle: s.inventoryPage}, prefix, true
	case rest == "/logout":
		return route{methods: post, handle: s.logout}, prefix, true
	case rest == "/status":
		return route{methods: get, handle: s.statusPage}, prefix, true
	case rest == "/audit":
		return route{methods: get, handle: s.auditPage}, prefix, true
	case strings.HasPrefix(rest, "/process/"):
		return route{methods: get, handle: s.processPage}, prefix, true
	}
	return route{}, prefix, false
}

func (s *Server) httpServer() *http.Server {
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		// "OPTIONS *" goes through the guard (refused) instead of Go's
		// built-in answer, which would skip the security headers.
		DisableGeneralOptionsHandler: true,
		// The default logger could print client details; nothing is logged.
		ErrorLog: log.New(io.Discard, "", 0),
	}
}

// ListenError is a failure to bind the validated address (exit 1).
type ListenError struct{ Err error }

func (e *ListenError) Error() string { return "cannot listen: " + e.Err.Error() }
func (e *ListenError) Unwrap() error { return e.Err }

// Running is a started dashboard: listening, token written.
type Running struct {
	URL       string
	TokenPath string
	ExpiresAt time.Time
	srv       *Server
	ln        listener
}

// Start binds the validated address, writes this start's token file (the
// only file write; research R3) and prepares the handler. On any error the
// listener is closed again and nothing is served.
func Start(base context.Context, cfg Config) (*Running, error) {
	if cfg.State == nil || cfg.Collect == nil {
		return nil, errors.New("dashboard: incomplete configuration")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
		cfg.Now = now
	}
	ln, bound, err := listenOn(cfg.Listen)
	if err != nil {
		return nil, &ListenError{Err: err}
	}
	token, err := NewToken()
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("generate token: %w", err)
	}
	path, err := WriteTokenFile(base, cfg.State, token, cfg.LockRetry)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	auth := NewAuth(token, now)
	cfg.Listen = bound
	srv, err := newServer(base, cfg, auth)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	return &Running{URL: "http://" + bound.String() + "/", TokenPath: path, ExpiresAt: auth.TokenExpiresAt(), srv: srv, ln: ln}, nil
}

// Close stops listening without serving (used when start-up output fails).
func (r *Running) Close() { _ = r.ln.Close() }

// Serve answers requests until ctx ends, then stops listening and drops every
// session (they live only in this process). It deletes nothing.
func (r *Running) Serve(ctx context.Context) error {
	hs := r.srv.httpServer()
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(r.ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := hs.Shutdown(sctx); err != nil {
		_ = hs.Close()
	}
	<-errc
	return nil
}
