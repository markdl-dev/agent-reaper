package dashboard

import (
	"bytes"
	"context"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/display"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/report"
	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

// pageNames are the templates rendered inside templates/layout.html.
var pageNames = []string{"login", "notfound", "inventory", "process", "unavailable", "status", "audit"}

func parsePages() (map[string]*template.Template, error) {
	out := map[string]*template.Template{}
	for _, name := range pageNames {
		t, err := template.New("layout.html").Funcs(templateFuncs).ParseFS(assets, "templates/layout.html", "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		out[name] = t
	}
	return out, nil
}

var templateFuncs = template.FuncMap{
	"timefmt":   func(t time.Time) string { return t.UTC().Format(time.RFC3339) },
	"timeexact": func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) },
	// audittime is the time format `audit` prints (milliseconds, UTC).
	"audittime": func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05.000") },
	// present is true for any value but nil, so a numeric 0 is still shown.
	"present": func(v any) bool { return v != nil },
}

// view is what every page template receives. CSRF is the session's token
// for the logout form; LoginCSRF the login form's nonce.
type view struct {
	Base      string // the session's page root, /s/<prefix> (DR-021)
	Title     string
	Authed    bool
	CSRF      string
	Nav       string
	Message   string
	LoginCSRF string
	Data      any
}

// render executes a page fully before writing, so a template error never
// sends a partial page; the error itself is not shown (FR-032).
func (s *Server) render(w http.ResponseWriter, code int, name string, v view) {
	var buf bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&buf, "layout.html", v); err != nil {
		plain(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

// loginPage renders the login form with a fresh nonce in a short-lived,
// script-inaccessible cookie and in a hidden field (research R5b). It shows
// nothing about the host.
func (s *Server) loginPage(w http.ResponseWriter, code int, msg string) {
	n, err := s.auth.NewLoginNonce()
	if err != nil {
		plain(w, http.StatusInternalServerError, "internal error")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: n, Path: "/login", MaxAge: int(nonceTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
	s.render(w, code, "login", view{Title: "Log in", Message: msg, LoginCSRF: n})
}

// base is the session's page root; its cookie is scoped to it (DR-021).
func base(sess Session) string { return "/s/" + sess.Prefix }

func (s *Server) notFound(w http.ResponseWriter, sess Session) {
	s.render(w, http.StatusNotFound, "notfound", view{Title: "Not found", Authed: true, CSRF: sess.CSRF, Base: base(sess),
		Message: "There is no such page."})
}

// login serves the form (GET) and the token exchange (POST, after the Origin
// and CSRF checks). The token is read from the form body only.
func (s *Server) login(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	if r.Method != http.MethodPost {
		s.loginPage(w, http.StatusOK, "")
		return
	}
	id, err := s.auth.Login(r.PostForm.Get("token"))
	switch {
	case errors.Is(err, ErrRateLimited):
		s.loginPage(w, http.StatusTooManyRequests, "Too many failed logins. Wait a minute, then try again.")
		return
	case err != nil:
		s.loginPage(w, http.StatusUnauthorized, "That token is not valid. A token works for one login within 10 minutes of start; restart serve for a new one.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: loginCookie, Value: "", Path: "/login", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	created, ok := s.auth.Session(id)
	if !ok {
		plain(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The cookie is scoped to the session's secret prefix: browsers send
	// cookies to every port of a host name, so a Path=/ cookie would reach
	// any other service on 127.0.0.1 or localhost (DR-021).
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: id, Path: base(created) + "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Location", base(created)+"/")
	w.WriteHeader(http.StatusSeeOther)
}

// logout ends the session (after the Origin and session-CSRF checks).
func (s *Server) logout(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	s.auth.Logout(sid)
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: base(sess) + "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Location", "/login")
	w.WriteHeader(http.StatusSeeOther)
}

func (s *Server) stylesheet(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	b, err := assets.ReadFile("static/style.css")
	if err != nil {
		plain(w, http.StatusInternalServerError, "internal error")
		return
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

// inventory is one shared collection: the classification result and the
// scan document built from it (data-model PageData).
type inventory struct {
	res     *classify.Result
	doc     report.Document
	visible map[int]bool // pids shown in doc (the default scan view)
}

func collectInventory(ctx context.Context, collect func(context.Context) (*classify.Result, error)) (*inventory, error) {
	res, err := collect(ctx)
	if err != nil {
		return nil, err
	}
	inv := &inventory{res: res, doc: report.BuildDocument(res, report.Filter{}), visible: map[int]bool{}}
	for _, p := range inv.doc.Processes {
		inv.visible[p.PID] = true
	}
	return inv, nil
}

// rowView is one process as the inventory and explanation pages show it;
// every value comes from the CLI's redacted documents.
type rowView struct {
	Base       string
	P          report.ProcessJSON
	Ref        string
	Protection string
	Evidence   string
	Command    string
	RSS        string
	CPU        string
	Age        string
}

func newRow(p report.ProcessJSON) rowView {
	r := rowView{P: p, Ref: strconv.Itoa(p.PID) + "-" + strconv.FormatInt(p.StartTime.UnixNano(), 10),
		Command: strings.Join(p.Argv, " "), RSS: "unknown", CPU: "unknown", Age: (time.Duration(p.AgeSeconds) * time.Second).String()}
	if p.Protection != nil {
		r.Protection = p.Protection.Class
	}
	codes := make([]string, 0, len(p.Evidence))
	for _, e := range p.Evidence {
		codes = append(codes, e.Code)
	}
	r.Evidence = strings.Join(codes, " ")
	if r.Command == "" {
		r.Command = "(arguments unavailable)"
	}
	if p.RSSKiB != nil {
		r.RSS = report.FormatRSS(p.RSSKiB) // the same format as scan
	}
	if p.CPUPercent != nil {
		r.CPU = strconv.FormatFloat(*p.CPUPercent, 'f', 1, 64) + "%"
	}
	return r
}

// dataView is shared by the inventory and explanation pages.
type dataView struct {
	CollectedAt time.Time
	Sampling    string // empty when CPU sampling worked
	Banner      string
	Summary     []summaryItem
	Rows        []rowView
	Shown, All  int
	Explain     report.ExplainDocument
	Row         rowView
	Unavailable string
	// Details is empty when the process's details were read, else the
	// (redacted) reason they are unavailable.
	Details string
}

type summaryItem struct {
	Verdict string
	Count   int
}

func baseData(inv *inventory) dataView {
	d := dataView{CollectedAt: inv.doc.GeneratedAt, Banner: display.Path(report.OverrideBanner(inv.res.Policy))}
	if !inv.doc.Sampling.Available {
		d.Sampling = "CPU sampling unavailable"
		if inv.doc.Sampling.Error != "" {
			d.Sampling += ": " + display.Path(inv.doc.Sampling.Error)
		}
		d.Sampling += "; CPU values are unknown, not zero."
	}
	return d
}

// unavailable renders a data page whose collection failed: shown as
// unavailable with the (redacted) reason, never as an empty healthy page.
func (s *Server) unavailable(w http.ResponseWriter, sess Session, nav, title string, at time.Time, err error) {
	if at.IsZero() {
		at = s.now()
	}
	s.render(w, http.StatusServiceUnavailable, "unavailable", view{Title: title, Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: nav,
		Data: dataView{CollectedAt: at, Unavailable: display.Path(err.Error())}})
}

// inventoryPage shows the process inventory as `scan` does (FR-040, FR-044).
func (s *Server) inventoryPage(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	inv, at, err := s.inv.get(r.Context())
	if err != nil {
		s.unavailable(w, sess, "inventory", "Processes", at, err)
		return
	}
	d := baseData(inv)
	for _, v := range taxonomy.AllVerdicts {
		d.Summary = append(d.Summary, summaryItem{Verdict: v, Count: inv.doc.Summary[v]})
	}
	for _, p := range inv.doc.Processes {
		row := newRow(p)
		row.Base = base(sess)
		d.Rows = append(d.Rows, row)
	}
	d.Shown, d.All = len(inv.doc.Processes), len(inv.res.Items)
	s.render(w, http.StatusOK, "inventory", view{Title: "Processes", Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: "inventory", Data: d})
}

// parseRef parses "<pid>-<start ns>" (data-model ProcessRef).
func parseRef(ref string) (int, int64, bool) {
	a, b, ok := strings.Cut(ref, "-")
	if !ok || !digits(a) || !digits(b) || len(a) > 10 || len(b) > 19 {
		return 0, 0, false
	}
	pid, err1 := strconv.Atoi(a)
	ns, err2 := strconv.ParseInt(b, 10, 64)
	return pid, ns, err1 == nil && err2 == nil && pid > 0
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// processPage shows one process as `explain` does (FR-041, FR-045). Only a
// reference to a process in the current inventory is shown; a gone process
// or a pid now held by another process gives 404 saying so. The reference
// itself is never echoed.
func (s *Server) processPage(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	_, rest, _ := splitPrefix(r.URL.Path)
	pid, ns, ok := parseRef(strings.TrimPrefix(rest, "/process/"))
	if !ok {
		s.notFound(w, sess)
		return
	}
	inv, at, err := s.inv.get(r.Context())
	if err != nil {
		s.unavailable(w, sess, "inventory", "Process", at, err)
		return
	}
	missing := func(msg string) {
		s.render(w, http.StatusNotFound, "notfound", view{Title: "Process not found", Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: "inventory", Message: msg})
	}
	if inv.res.Snapshot.Changed[pid] {
		missing("This process changed identity during inspection; reload the process list.")
		return
	}
	it := inv.res.Items[pid]
	if it != nil && !inv.visible[pid] {
		it = nil // hidden by the default view: only inventory rows can be opened
	}
	switch {
	case it == nil:
		missing("This process is not in the current inventory: it is gone (exited), or the link is out of date.")
		return
	case it.Process.StartTime.UnixNano() != ns:
		missing("This process id now belongs to a different process (changed identity); the original process is gone.")
		return
	}
	d := baseData(inv)
	d.Explain = report.BuildExplainDocument(inv.res, it)
	d.Row = newRow(d.Explain.Process)
	if !it.Process.DetailsReadable {
		d.Details = "unavailable"
		if it.Process.ReadError != "" {
			d.Details += ": " + display.Path(it.Process.ReadError)
		}
	}
	s.render(w, http.StatusOK, "process", view{Title: "Process " + strconv.Itoa(pid), Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: "inventory", Data: d})
}

// statusData is one status collection: the same document and text as
// `status --json` and `status` (FR-042).
type statusData struct {
	doc  report.StatusJSON
	text string
}

func collectStatus(ctx context.Context, status func(context.Context) monitor.View, home string) (*statusData, error) {
	if status == nil {
		return nil, errors.New("status is not configured")
	}
	v := status(ctx)
	var b bytes.Buffer
	if err := report.WriteStatusText(&b, v, home); err != nil {
		return nil, err
	}
	return &statusData{doc: report.Status(v, home, "status"), text: b.String()}, nil
}

// statusPage shows host resources, alert states, the agent view, growth, the
// optional gateway check and the history summary as `status` does.
func (s *Server) statusPage(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	st, at, err := s.st.get(r.Context())
	if err != nil {
		s.unavailable(w, sess, "status", "Status", at, err)
		return
	}
	s.render(w, http.StatusOK, "status", view{Title: "Status", Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: "status",
		Data: statusView{CollectedAt: st.doc.Time, Doc: st.doc, Text: st.text}})
}

type statusView struct {
	CollectedAt time.Time
	Doc         report.StatusJSON
	Text        string
}

// auditData is one ledger read without the state lock (FR-046).
type auditData struct {
	doc         report.AuditDoc
	unconfirmed bool // stable transient anchor problems (DR-022)
}

const auditPageSize = 100

func collectAudit(read func() (*audit.Log, error)) (*auditData, error) {
	if read == nil {
		return nil, errors.New("audit is not configured")
	}
	v, err := audit.ViewWithoutLock(read, 100*time.Millisecond)
	if err != nil {
		return nil, err
	}
	return &auditData{doc: report.BuildAuditDoc(v.Log, report.AuditFilter{}, v.Problems, v.InProgress), unconfirmed: v.Unconfirmed}, nil
}

type auditRow struct {
	R      audit.Record
	Detail string // the same detail text as `audit`
}

type auditView struct {
	CollectedAt time.Time
	Records     []auditRow
	Problems    []audit.Problem
	InProgress  bool
	Unconfirmed bool
	Page, Pages int
	Total       int
	Prev, Next  int
}

// auditPage shows the audit history as `audit` does, newest first, 100
// records per page (data-model AuditPage). An invalid page number is 400.
func (s *Server) auditPage(w http.ResponseWriter, r *http.Request, sid string, sess Session) {
	page := 1
	// ParseForm reports a malformed query (for example %ZZ) as an error;
	// r.URL.Query() would silently drop the pair.
	if err := r.ParseForm(); err != nil {
		plain(w, http.StatusBadRequest, "bad request: malformed query")
		return
	}
	if q, ok := r.Form["page"]; ok {
		if len(q) != 1 || !digits(q[0]) || len(q[0]) > 7 {
			plain(w, http.StatusBadRequest, "bad request: page must be a whole number from 1")
			return
		}
		page, _ = strconv.Atoi(q[0])
		if page < 1 {
			plain(w, http.StatusBadRequest, "bad request: page must be a whole number from 1")
			return
		}
	}
	ad, at, err := s.au.get(r.Context())
	if err != nil {
		s.unavailable(w, sess, "audit", "Audit", at, err)
		return
	}
	// Newest first, touching only this page's records (no copy of the whole
	// ledger per request).
	all := ad.doc.Records
	n := len(all)
	v := auditView{CollectedAt: at, Problems: ad.doc.Problems, InProgress: ad.doc.InProgress, Unconfirmed: ad.unconfirmed, Page: page, Total: n}
	v.Pages = max((n+auditPageSize-1)/auditPageSize, 1)
	for i := n - 1 - (page-1)*auditPageSize; i >= 0 && i > n-1-page*auditPageSize; i-- {
		v.Records = append(v.Records, auditRow{R: all[i], Detail: report.AuditDetail(all[i])})
	}
	if page > 1 {
		v.Prev = page - 1
	}
	if page < v.Pages {
		v.Next = page + 1
	}
	s.render(w, http.StatusOK, "audit", view{Title: "Audit", Authed: true, CSRF: sess.CSRF, Base: base(sess), Nav: "audit", Data: v})
}
