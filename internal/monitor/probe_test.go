package monitor

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
)

// loopbackServer is a local fixture bound to 127.0.0.1 on an ephemeral port.
func loopbackServer(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func probe(t *testing.T, url string, timeout time.Duration) ProbeResult {
	t.Helper()
	return ProbeHealth(context.Background(), url, timeout)
}

func TestProbeOK(t *testing.T) {
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
			w.WriteHeader(400)
			return
		}
		w.Write([]byte("ok"))
	})
	r := probe(t, srv.URL+"/healthz", 2*time.Second)
	if r.Outcome != ProbeOK || r.Reason != ProbeReasonOK || r.HTTPStatus != 200 || r.Latency <= 0 || r.Address != srv.URL+"/healthz" || r.Timeout != 2 {
		t.Fatalf("result = %+v", r)
	}
}

func TestProbeHTTPStatusCritical(t *testing.T) {
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) })
	if r := probe(t, srv.URL+"/readyz", time.Second); r.Outcome != ProbeCritical || r.Reason != ProbeReasonStatus || r.HTTPStatus != 500 {
		t.Fatalf("result = %+v", r)
	}
}

func TestProbeTimeoutCritical(t *testing.T) {
	release := make(chan struct{})
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	start := time.Now()
	r := probe(t, srv.URL+"/healthz", 200*time.Millisecond)
	if r.Outcome != ProbeCritical || r.Reason != ProbeReasonTimeout || r.HTTPStatus != 0 {
		t.Fatalf("result = %+v", r)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout not enforced: %s", time.Since(start))
	}
}

func TestProbeRefusedCritical(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	if r := probe(t, "http://"+addr+"/healthz", time.Second); r.Outcome != ProbeCritical || r.Reason != ProbeReasonRefused {
		t.Fatalf("result = %+v", r)
	}
}

func TestProbeRedirectNotFollowed(t *testing.T) {
	var followed atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) })
	mux.HandleFunc("/elsewhere", func(w http.ResponseWriter, r *http.Request) { followed.Add(1) })
	srv := loopbackServer(t, mux.ServeHTTP)
	r := probe(t, srv.URL+"/healthz", time.Second)
	if r.Outcome != ProbeCritical || r.Reason != ProbeReasonRedirect || r.HTTPStatus != 302 {
		t.Fatalf("result = %+v", r)
	}
	if followed.Load() != 0 {
		t.Fatal("redirect followed")
	}
}

// At most 4 KiB of the body is read: the client closes the connection, so
// the server cannot deliver a 10 MiB body.
// A 2xx header followed by a body that stalls past the timeout is a timeout,
// not a healthy result.
func TestProbeStalledBodyTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	start := time.Now()
	r := probe(t, srv.URL+"/healthz", 200*time.Millisecond)
	if r.Outcome != ProbeCritical || r.Reason != ProbeReasonTimeout || r.HTTPStatus != 200 {
		t.Fatalf("result = %+v", r)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout not enforced: %s", time.Since(start))
	}
}

func TestProbeBodyBounded(t *testing.T) {
	var wrote atomic.Int64
	var completed atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		defer wg.Done()
		w.Header().Set("Content-Length", "10485760")
		chunk := make([]byte, 64<<10)
		for i := 0; i < 160; i++ {
			n, err := w.Write(chunk)
			wrote.Add(int64(n))
			if err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
		completed.Store(true)
	})
	r := probe(t, srv.URL+"/healthz", 5*time.Second)
	if r.Outcome != ProbeOK {
		t.Fatalf("result = %+v", r)
	}
	wg.Wait()
	if completed.Load() {
		t.Fatalf("server delivered the whole 10 MiB body (%d bytes); the probe read more than its limit", wrote.Load())
	}
	if probeBodyLimit != 4<<10 {
		t.Fatalf("body limit = %d", probeBodyLimit)
	}
}

// No credentials, cookies or authorization headers; a single GET.
func TestProbeSendsNoCredentials(t *testing.T) {
	var mu sync.Mutex
	var hdr http.Header
	var hits atomic.Int32
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		hdr = r.Header.Clone()
		mu.Unlock()
	})
	probe(t, srv.URL+"/healthz", time.Second)
	mu.Lock()
	defer mu.Unlock()
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if hdr.Get(h) != "" {
			t.Fatalf("probe sent %s", h)
		}
	}
	if hits.Load() != 1 {
		t.Fatalf("requests = %d, want 1", hits.Load())
	}
}

// Proxy settings in the environment are ignored.
func TestProbeIgnoresProxyEnv(t *testing.T) {
	var proxied atomic.Int32
	proxy := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) { proxied.Add(1); w.WriteHeader(502) })
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	srv := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {})
	if r := probe(t, srv.URL+"/healthz", time.Second); r.Outcome != ProbeOK {
		t.Fatalf("result = %+v", r)
	}
	if proxied.Load() != 0 {
		t.Fatal("request went through the proxy")
	}
}

// Defence in depth: the dial guard refuses any non-loopback address, even
// if one were to reach the client.
func TestProbeDialGuard(t *testing.T) {
	for _, addr := range []string{"10.0.0.1:80", "192.168.1.1:9000", "0.0.0.0:80", "127.0.0.2:80", "[fe80::1]:80", "example.com:80", "localhost:80"} {
		conn, err := loopbackDial(context.Background(), "tcp", addr)
		if err == nil {
			conn.Close()
			t.Errorf("dialled %s", addr)
		}
	}
	r := probe(t, "http://10.0.0.1:9/healthz", time.Second)
	if r.Outcome != ProbeCritical || r.Reason != ProbeReasonError {
		t.Fatalf("non-loopback probe = %+v", r)
	}
}

// History keeps outcome, status, latency and reason only (FR-036).
func TestProbeRecordedProjection(t *testing.T) {
	r := ProbeResult{Address: "http://127.0.0.1:1/healthz", Timeout: 2, Outcome: ProbeOK, HTTPStatus: 200, Latency: 0.01, Reason: ProbeReasonOK}
	b, _ := json.Marshal(r.Recorded())
	if strings.Contains(string(b), "127.0.0.1") || strings.Contains(string(b), "address") || strings.Contains(string(b), "timeout") {
		t.Fatalf("recorded probe = %s", b)
	}
	for _, f := range []string{`"outcome":"ok"`, `"http_status":200`, `"latency":0.01`, `"reason":"ok"`} {
		if !strings.Contains(string(b), f) {
			t.Fatalf("recorded probe %s lacks %s", b, f)
		}
	}
}

func TestProbeObservation(t *testing.T) {
	ok := probeObservation(&ProbeResult{Outcome: ProbeOK, Reason: ProbeReasonOK})
	bad := probeObservation(&ProbeResult{Outcome: ProbeCritical, Reason: ProbeReasonTimeout})
	if ok.Subject != SubjProbe || !ok.Readable || ok.Cond.Crit || !ok.Cond.CritClear || ok.Host {
		t.Fatalf("ok = %+v", ok)
	}
	if !bad.Readable || !bad.Cond.Crit || bad.Value != ProbeReasonTimeout || bad.Host {
		t.Fatalf("critical = %+v", bad)
	}
}

// The collector runs the configured probe beside the sample; without a
// probe nothing is contacted (FR-033).
func TestCollectorRunsConfiguredProbe(t *testing.T) {
	c := collector(darwinFake())
	if s := c.Collect(context.Background()); s.Probe != nil {
		t.Fatalf("probe without configuration: %+v", s.Probe)
	}
	var calls atomic.Int32
	c.Probe = &ProbeConfig{URL: "http://127.0.0.1:1/healthz", Timeout: time.Second,
		Do: func(ctx context.Context, url string, timeout time.Duration) ProbeResult {
			calls.Add(1)
			return ProbeResult{Address: url, Timeout: timeout.Seconds(), Outcome: ProbeOK, HTTPStatus: 204, Reason: ProbeReasonOK}
		}}
	s := c.Collect(context.Background())
	if calls.Load() != 1 || s.Probe == nil || s.Probe.HTTPStatus != 204 || s.Probe.Address != "http://127.0.0.1:1/healthz" {
		t.Fatalf("probe = %+v calls=%d", s.Probe, calls.Load())
	}
}

// History records the projection only, and a record carrying an address is
// invalid.
func TestRecorderStoresProbeProjection(t *testing.T) {
	d := privateState(t)
	s := at(0)
	s.Probe = &ProbeResult{Address: "http://127.0.0.1:9/healthz", Timeout: 2, Outcome: ProbeCritical, HTTPStatus: 500, Latency: 0.002, Reason: ProbeReasonStatus}
	res := recorder(d).Record(s, func(s Sample, hv HistoryView) View {
		return View{Observations: []alert.Observation{probeObservation(s.Probe)}}
	})
	if !res.Recorded || res.State.Subjects[SubjProbe].Tier != alert.Critical {
		t.Fatalf("result = %+v", res)
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Latest == nil || v.Latest.Sample.Probe == nil || v.Latest.Sample.Probe.Address != "" || v.Latest.Sample.Probe.HTTPStatus != 500 {
		t.Fatalf("recorded probe = %+v", v.Latest)
	}
	for _, bad := range []ProbeResult{
		{Address: "http://127.0.0.1:9/healthz", Outcome: ProbeOK, Reason: ProbeReasonOK},
		{Outcome: "fine", Reason: ProbeReasonOK},
		{Outcome: ProbeOK, Reason: "connection reset by peer"},
		{Outcome: ProbeCritical, Reason: ProbeReasonOK},
		{Outcome: ProbeOK, Reason: ProbeReasonOK, Latency: -1},
	} {
		if validProbe(&bad) {
			t.Errorf("accepted %+v", bad)
		}
	}
}
