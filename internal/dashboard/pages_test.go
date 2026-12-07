package dashboard

import (
	"context"
	"encoding/json"
	"html"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/classify"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/report"
)

const evilName = `<script>alert("x")</script>`
const evilArg = `"><img src=x onerror=alert(1)>`

// hostileResult has process data that tries to inject markup.
func hostileResult(now time.Time) *classify.Result {
	start := now.Add(-time.Hour).Truncate(time.Microsecond)
	parent := &proc.Process{Identity: proc.Identity{PID: 10, StartTime: start, UID: os.Getuid(), Executable: "/bin/" + evilName}, PPID: 1, Comm: evilName}
	p := &proc.Process{
		Identity: proc.Identity{PID: 11, StartTime: start, UID: os.Getuid(), Executable: "/opt/" + evilName},
		PPID:     10, Comm: evilName, Argv: []string{evilName, evilArg, "https://example.com/not-a-reference"},
	}
	parent.ReadError = "permission denied " + evilName // details unreadable
	p.DetailsReadable = true
	hidden := &proc.Process{Identity: proc.Identity{PID: 12, StartTime: start, UID: os.Getuid() + 1, Executable: "/usr/sbin/hidden-daemon"}, PPID: 1, Comm: "hidden-daemon"}
	snap := &proc.Snapshot{Taken: now, Platform: "test", Processes: map[int]*proc.Process{10: parent, 11: p, 12: hidden}, Changed: map[int]bool{}}
	pol := policy.Default()
	pol.Source = "(test policy " + evilArg + ")"
	mk := func(p *proc.Process) *classify.Item {
		return &classify.Item{Process: p, AgentRelated: true, Lineage: classify.LineageAttached, Activity: classify.ActivityIdle,
			Verdict: "unknown", Reason: "reason " + evilName,
			Evidence: []classify.Evidence{{Code: "x-" + evilArg, Fact: evilName, Source: evilArg, Effect: classify.Supports}}}
	}
	rss := int64(512)
	p.RSSKiB = &rss
	items11 := mk(p)
	items11.Protection = &classify.Protection{Class: "policy", Rule: "protect-rule-x", Source: "/etc/agent-reaper/policy.toml"}
	other := &classify.Item{Process: hidden, Lineage: classify.LineageDetached, Activity: classify.ActivityIdle, Verdict: "not-agent", Reason: "not an agent process"}
	return &classify.Result{Snapshot: snap, Policy: pol, Items: map[int]*classify.Item{10: mk(parent), 11: items11, 12: other}}
}

func hostileHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	srv, err := newServer(context.Background(), Config{
		Listen:  ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect: func(context.Context) (*classify.Result, error) { return hostileResult(h.clock.now()), nil },
		Now:     h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	return h
}

func processPath(r *classify.Result, pid int) string {
	return "/process/" + strconv.Itoa(pid) + "-" + strconv.FormatInt(r.Items[pid].Process.StartTime.UnixNano(), 10)
}

// T027 / FR-033 — every page escapes process data.
func TestPagesEscapeProcessData(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	inv := h.do(req{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}})
	proc := h.do(req{method: "GET", path: at(sc, processPath(hostileResult(h.clock.now()), 11)), cookies: []*http.Cookie{sc}})
	for name, r := range map[string]*http.Response{"inventory": inv, "process": proc} {
		body := bodyOf(t, r)
		if r.StatusCode != 200 {
			t.Fatalf("%s: %d", name, r.StatusCode)
		}
		for _, raw := range []string{"<script", "<img", `onerror=alert(1)>`} {
			if strings.Contains(body, raw) {
				t.Errorf("%s: unescaped markup %q in page", name, raw)
			}
		}
		if !strings.Contains(body, "&lt;script&gt;") || !strings.Contains(body, "&#34;&gt;&lt;img src=x onerror=alert(1)&gt;") {
			t.Errorf("%s: process name or argument not shown escaped", name)
		}
	}
}

var refAttr = regexp.MustCompile(`(?i)\b(src|href|action|formaction|srcset|poster|data)\s*=\s*"([^"]*)"`)

// T027 / SC-009, FR-050 — no page refers to another origin and no page has
// script; the stylesheet imports nothing.
func TestPagesReferenceOnlyTheirOwnOrigin(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	csrf, lc := h.loginForm()
	_ = csrf
	pages := map[string]*http.Response{
		"login":     h.do(req{method: "GET", path: "/login", cookies: []*http.Cookie{lc}}),
		"401":       h.do(req{method: "GET", path: "/"}),
		"inventory": h.do(req{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}}),
		"process":   h.do(req{method: "GET", path: at(sc, processPath(hostileResult(h.clock.now()), 11)), cookies: []*http.Cookie{sc}}),
		"404":       h.do(req{method: "GET", path: at(sc, "/nope"), cookies: []*http.Cookie{sc}}),
		"gone":      h.do(req{method: "GET", path: at(sc, "/process/99-1"), cookies: []*http.Cookie{sc}}),
	}
	for name, r := range pages {
		body := bodyOf(t, r)
		if strings.Contains(strings.ToLower(body), "<script") || strings.Contains(strings.ToLower(body), "<iframe") {
			t.Errorf("%s: page has script or frames", name)
		}
		for _, m := range refAttr.FindAllStringSubmatch(body, -1) {
			if !strings.HasPrefix(m[2], "/") || strings.HasPrefix(m[2], "//") {
				t.Errorf("%s: %s=%q is not a same-origin path", name, m[1], m[2])
			}
		}
		if strings.Contains(body, " style=") || strings.Contains(body, "<style") {
			t.Errorf("%s: inline style (blocked by the content security policy)", name)
		}
	}
	err := fs.WalkDir(assets, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := assets.ReadFile(p)
		src := strings.ToLower(string(b))
		for _, bad := range []string{"http://", "https://", "@import", "url(", "<script", "//cdn"} {
			if strings.Contains(src, bad) {
				t.Errorf("embedded %s contains %q", p, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// FR-044 — unavailable values are shown as such, never as healthy; the
// collection time is on every data page.
func TestPagesShowUnavailableStates(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	for _, path := range []string{"/", processPath(hostileResult(h.clock.now()), 11)} {
		body := bodyOf(t, h.do(req{method: "GET", path: at(sc, path), cookies: []*http.Cookie{sc}}))
		if !strings.Contains(body, `<time class="collected" datetime="`) {
			t.Errorf("%s: no collection time", path)
		}
		// The fixture has no RSS/CPU and sampling was unavailable.
		if !strings.Contains(body, "unknown") || !strings.Contains(body, "CPU sampling unavailable") {
			t.Errorf("%s: unavailable values not shown as such", path)
		}
	}
}

// A collection failure is shown as unavailable with its reason (redacted),
// not as an empty healthy page.
func TestInventoryCollectionError(t *testing.T) {
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	srv, err := newServer(context.Background(), Config{
		Listen: ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect: func(context.Context) (*classify.Result, error) {
			return nil, errorString("collector failed --token=" + "abcdefghijklmnop1234")
		},
		Now: h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	r := h.do(req{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}})
	body := bodyOf(t, r)
	if r.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "unavailable") {
		t.Fatalf("collection error: %d", r.StatusCode)
	}
	if !strings.Contains(body, `<time class="collected" datetime="`) {
		t.Fatal("unavailable page does not state when the collection was attempted")
	}
	if strings.Contains(body, "abcdefghijklmnop1234") {
		t.Fatal("collection error shown unredacted")
	}
}

// Review pass 1: only processes shown in the inventory document can be
// opened; a process hidden by the default view gives 404 like an unknown one.
func TestProcessPageOnlyForVisibleRows(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	res := hostileResult(h.clock.now())
	if r := h.do(req{method: "GET", path: at(sc, processPath(res, 12)), cookies: []*http.Cookie{sc}}); r.StatusCode != http.StatusNotFound {
		t.Fatalf("hidden process: %d", r.StatusCode)
	}
	if body := bodyOf(t, h.do(req{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}})); strings.Contains(body, "hidden-daemon") {
		t.Fatal("hidden process listed")
	}
}

// Review pass 1: unreadable process details are shown as unavailable with
// the (redacted, escaped) reason, never as an empty environment.
func TestProcessPageUnreadableDetails(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	body := bodyOf(t, h.do(req{method: "GET", path: at(sc, processPath(hostileResult(h.clock.now()), 10)), cookies: []*http.Cookie{sc}}))
	if strings.Contains(body, "0 variable names") || !strings.Contains(body, `<td class="envkeys">unavailable</td>`) ||
		!strings.Contains(body, "permission denied &lt;script&gt;") {
		t.Fatal("unreadable details not shown as unavailable with the reason")
	}
	body = bodyOf(t, h.do(req{method: "GET", path: at(sc, processPath(hostileResult(h.clock.now()), 11)), cookies: []*http.Cookie{sc}}))
	if !strings.Contains(body, `<td class="envkeys">0</td>`) {
		t.Fatal("readable process: environment-name count missing")
	}
}

// Review pass 5: the explanation shows the protection rule and source, and
// RSS uses the CLI's own format (no integer-MiB rounding to zero).
func TestProcessPageProtectionAndRSS(t *testing.T) {
	h := hostileHarness(t)
	sc := h.login()
	res := hostileResult(h.clock.now())
	body := bodyOf(t, h.do(req{method: "GET", path: at(sc, processPath(res, 11)), cookies: []*http.Cookie{sc}}))
	for _, want := range []string{"protect-rule-x", "/etc/agent-reaper/policy.toml", "512K"} {
		if !strings.Contains(body, want) {
			t.Errorf("explanation page missing %q", want)
		}
	}
	if strings.Contains(body, "0 MiB") {
		t.Error("sub-MiB RSS shown as 0 MiB")
	}
	inv := bodyOf(t, h.do(req{method: "GET", path: at(sc, "/"), cookies: []*http.Cookie{sc}}))
	if !strings.Contains(inv, `<td class="rss">512K</td>`) {
		t.Error("inventory RSS not in the CLI format")
	}
}

type errorString string

func (e errorString) Error() string { return string(e) }

// T036 (paging; data-model AuditPage): 100 records per page, newest first;
// a page past the end is empty; an invalid page number is 400.
func TestAuditPaging(t *testing.T) {
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	var recs []audit.Record
	for i := 1; i <= 250; i++ {
		recs = append(recs, audit.Record{Seq: int64(i), Time: h.clock.now(), Type: audit.TypePlanCreated, Plan: "p"})
	}
	srv, err := newServer(context.Background(), Config{
		Listen:    ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect:   func(context.Context) (*classify.Result, error) { return fakeResult(h.clock.now()), nil },
		ReadAudit: func() (*audit.Log, error) { return &audit.Log{Records: recs}, nil },
		Now:       h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	seqs := func(page string) (int, []string) {
		r := h.do(req{method: "GET", path: at(sc, "/audit"+page), cookies: []*http.Cookie{sc}})
		var out []string
		for _, m := range regexp.MustCompile(`data-seq="(\d+)"`).FindAllStringSubmatch(bodyOf(t, r), -1) {
			out = append(out, m[1])
		}
		return r.StatusCode, out
	}
	code, p1 := seqs("")
	if code != 200 || len(p1) != 100 || p1[0] != "250" || p1[99] != "151" {
		t.Fatalf("page 1: %d, %d rows, %v…", code, len(p1), p1[:min(3, len(p1))])
	}
	if _, p3 := seqs("?page=3"); len(p3) != 50 || p3[0] != "50" || p3[49] != "1" {
		t.Fatalf("page 3: %d rows", len(p3))
	}
	if code, p4 := seqs("?page=4"); code != 200 || len(p4) != 0 {
		t.Fatalf("page 4: %d, %d rows", code, len(p4))
	}
	for _, bad := range []string{"?page=0", "?page=-1", "?page=x", "?page=1&page=2", "?page=", "?page=12345678", "?page=%ZZ", "?x=%ZZ&page=1"} {
		if code, _ := seqs(bad); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	// Status not configured: shown as unavailable, never as healthy.
	r := h.do(req{method: "GET", path: at(sc, "/status"), cookies: []*http.Cookie{sc}})
	if r.StatusCode != http.StatusServiceUnavailable || !strings.Contains(bodyOf(t, r), "unavailable") {
		t.Fatalf("unconfigured status: %d", r.StatusCode)
	}
}

// Review B pass 1: each audit row carries the CLI's own detail text (digest,
// expiry, counts, missing members, reason).
func TestAuditDetailMatchesCLI(t *testing.T) {
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	exp := h.clock.now().Add(time.Hour)
	m := &audit.Member{PID: 7, Comm: "node", Category: "orphans"}
	recs := []audit.Record{
		{Seq: 1, Time: h.clock.now().Add(123 * time.Millisecond), Type: audit.TypePlanCreated, Plan: "p1", Digest: strings.Repeat("a", 64), Kind: audit.KindCleanup, Expires: &exp},
		{Seq: 2, Time: h.clock.now(), Type: audit.TypeOutcome, Plan: "p1", Member: m, Outcome: audit.OutcomeSkipped, Reason: "busy"},
		{Seq: 3, Time: h.clock.now(), Type: audit.TypeApplyEnded, Plan: "p1", Counts: map[string]int{audit.OutcomeDone: 2}},
		{Seq: 4, Time: h.clock.now(), Type: audit.TypeInterrupted, Plan: "p1", Missing: []int{7, 8}},
	}
	srv, err := newServer(context.Background(), Config{
		Listen:    ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect:   func(context.Context) (*classify.Result, error) { return fakeResult(h.clock.now()), nil },
		ReadAudit: func() (*audit.Log, error) { return &audit.Log{Records: recs}, nil },
		Now:       h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	body := bodyOf(t, h.do(req{method: "GET", path: at(sc, "/audit"), cookies: []*http.Cookie{sc}}))
	// Times keep audit's millisecond precision (review B pass 3).
	if !strings.Contains(body, "2026-12-05 12:00:00.123") {
		t.Error("audit time shown without milliseconds")
	}
	for _, r := range recs {
		if want := html.EscapeString(report.AuditDetail(r)); want == "" || !strings.Contains(body, want) {
			t.Errorf("record %d: detail %q missing", r.Seq, want)
		}
	}
}

// Review B pass 1: a status value or threshold of zero is shown, not hidden.
func TestStatusShowsZeroValues(t *testing.T) {
	h := newHarness(t)
	var doc report.StatusJSON
	if err := json.Unmarshal([]byte(`{"overall":"ok","states":{"host.metrics":{"state":"ok","tier":"ok","value":0,"threshold":0}}}`), &doc); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.srv.render(w, 200, "status", view{Title: "Status", Authed: true, Base: "/s/x", Data: statusView{Doc: doc}})
	body := w.Body.String()
	if !strings.Contains(body, `<td class="value">0</td>`) || !strings.Contains(body, `<td class="threshold">0</td>`) {
		t.Fatalf("zero value or threshold not shown")
	}
}

// Review B pass 2: a ledger read that blocks is bounded by the collection
// limit, and while it is still stuck no second read is started.
func TestAuditReadBoundedByLimit(t *testing.T) {
	old := collectionLimit
	collectionLimit = 200 * time.Millisecond
	defer func() { collectionLimit = old }()
	release := make(chan struct{})
	var reads atomic.Int32
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	srv, err := newServer(context.Background(), Config{
		Listen:  ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect: func(context.Context) (*classify.Result, error) { return fakeResult(h.clock.now()), nil },
		ReadAudit: func() (*audit.Log, error) {
			reads.Add(1)
			<-release
			return &audit.Log{}, nil
		},
		Now: h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	start := time.Now()
	r := h.do(req{method: "GET", path: at(sc, "/audit"), cookies: []*http.Cookie{sc}})
	if r.StatusCode != http.StatusServiceUnavailable || time.Since(start) > 2*time.Second {
		t.Fatalf("blocked read: %d after %v", r.StatusCode, time.Since(start))
	}
	r = h.do(req{method: "GET", path: at(sc, "/audit"), cookies: []*http.Cookie{sc}})
	if r.StatusCode != http.StatusServiceUnavailable || reads.Load() != 1 {
		t.Fatalf("second request: %d, %d reads started", r.StatusCode, reads.Load())
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	if r := h.do(req{method: "GET", path: at(sc, "/audit"), cookies: []*http.Cookie{sc}}); r.StatusCode != 200 {
		t.Fatalf("after the read finished: %d", r.StatusCode)
	}
}

// Review B pass 4: a status collection that blocks (for example on hung
// history storage) is bounded by the collection limit; no second call starts
// while it is stuck.
func TestStatusBoundedByLimit(t *testing.T) {
	old := collectionLimit
	collectionLimit = 200 * time.Millisecond
	defer func() { collectionLimit = old }()
	release := make(chan struct{})
	var calls atomic.Int32
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	srv, err := newServer(context.Background(), Config{
		Listen:  ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect: func(context.Context) (*classify.Result, error) { return fakeResult(h.clock.now()), nil },
		Status: func(context.Context) monitor.View {
			calls.Add(1)
			<-release
			return monitor.View{}
		},
		Now: h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	start := time.Now()
	if r := h.do(req{method: "GET", path: at(sc, "/status"), cookies: []*http.Cookie{sc}}); r.StatusCode != http.StatusServiceUnavailable || time.Since(start) > 2*time.Second {
		t.Fatalf("blocked status: %d after %v", r.StatusCode, time.Since(start))
	}
	if r := h.do(req{method: "GET", path: at(sc, "/status"), cookies: []*http.Cookie{sc}}); r.StatusCode != http.StatusServiceUnavailable || calls.Load() != 1 {
		t.Fatalf("second request: %d, %d calls", r.StatusCode, calls.Load())
	}
	close(release)
}

// Review B pass 5: the in-progress note does not claim an incomplete line
// (an active writer can be detected without one).
func TestAuditInProgressWording(t *testing.T) {
	h := newHarness(t)
	w := httptest.NewRecorder()
	h.srv.render(w, 200, "audit", view{Title: "Audit", Authed: true, Base: "/s/x", Data: auditView{InProgress: true, Page: 1, Pages: 1}})
	body := w.Body.String()
	if !strings.Contains(body, "possibly in progress") || strings.Contains(body, "incomplete") {
		t.Fatalf("in-progress wording: %q", body)
	}
}

// Review B pass 12 (DR-022): transient anchor problems that stay unchanged
// across the lock-free re-reads are shown as unconfirmed: every problem is
// listed, the page neither claims damage nor a write in progress as fact,
// and it points to the locked `agent-reaper audit` for the definitive check.
func TestAuditUnconfirmedTransientState(t *testing.T) {
	h := &harness{t: t, clock: newClock(), token: mustToken(t)}
	h.auth = NewAuth(h.token, h.clock.now)
	problems := []audit.Problem{
		{Line: 5, Msg: "ledger anchor is stale (2 of 5 records); the anchor was rolled back", Transient: true},
		{Line: 5, Msg: "ledger anchor missing (audit.head); trailing records may have been removed", Transient: true},
	}
	srv, err := newServer(context.Background(), Config{
		Listen:    ListenAddress{IP: netip.MustParseAddr("127.0.0.1"), Port: 7341, Kind: KindLoopback},
		Collect:   func(context.Context) (*classify.Result, error) { return fakeResult(h.clock.now()), nil },
		ReadAudit: func() (*audit.Log, error) { return &audit.Log{Problems: problems}, nil },
		Now:       h.clock.now,
	}, h.auth)
	if err != nil {
		t.Fatal(err)
	}
	h.srv = srv
	sc := h.login()
	r := h.do(req{method: "GET", path: at(sc, "/audit"), cookies: []*http.Cookie{sc}})
	body := bodyOf(t, r)
	if r.StatusCode != 200 {
		t.Fatalf("status %d", r.StatusCode)
	}
	for _, p := range problems {
		if !strings.Contains(body, html.EscapeString(p.Msg)) {
			t.Errorf("problem not shown: %q", p.Msg)
		}
	}
	for _, want := range []string{`class="notice unconfirmed"`, "unconfirmed", "possibly", "<code>agent-reaper audit</code>"} {
		if !strings.Contains(body, want) {
			t.Errorf("unconfirmed page lacks %q", want)
		}
	}
	if strings.Contains(body, "This is not damage") || strings.Contains(body, "being written right now") {
		t.Errorf("unconfirmed state presented as a write in progress: %q", body)
	}
}
