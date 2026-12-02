package e2e

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// probeFixture is a local HTTP server bound to 127.0.0.1 on an ephemeral
// port; mode selects its behaviour. It records requests and headers.
type probeFixture struct {
	addr     string
	mode     atomic.Value // string
	requests atomic.Int32
	mu       sync.Mutex
	headers  []http.Header
}

const probeSecret = "ghp_" + "Pb7Kq2LmN8pR4sT6vW1yB3dF5hJ7kM0nQ2rX"

func newProbeFixture(t *testing.T) *probeFixture {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &probeFixture{addr: ln.Addr().String()}
	f.mode.Store("ok")
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		f.mu.Lock()
		f.headers = append(f.headers, r.Header.Clone())
		f.mu.Unlock()
		switch f.mode.Load().(string) {
		case "ok":
			fmt.Fprintf(w, "healthy token=%s\n", probeSecret) // a body must never be shown or recorded
		case "500":
			w.WriteHeader(500)
			fmt.Fprintf(w, "internal error %s\n", probeSecret)
		case "redirect":
			http.Redirect(w, r, "http://192.0.2.1:80/healthz", http.StatusFound)
		case "slow":
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return f
}

type probeDoc struct {
	Sample struct {
		Probe *struct {
			Address    string  `json:"address"`
			Timeout    float64 `json:"timeout"`
			Outcome    string  `json:"outcome"`
			HTTPStatus int     `json:"http_status"`
			Latency    float64 `json:"latency"`
			Reason     string  `json:"reason"`
		} `json:"probe"`
	} `json:"sample"`
	States map[string]map[string]any `json:"states"`
}

// T053 / SC-003, SC-008: each outcome against a local fixture, the output
// line, and a history with no body, address or free-form error text.
func TestProbeFixture(t *testing.T) {
	e := newEnv(t)
	f := newProbeFixture(t)
	url := "http://" + f.addr + "/healthz"
	pol := e.writePolicy(fmt.Sprintf("version = 1\n[monitor.openclaw]\nhealth_url = %q\ntimeout = \"500ms\"\n", url))
	closed, _ := net.Listen("tcp", "127.0.0.1:0")
	refusedURL := "http://" + closed.Addr().String() + "/readyz"
	closed.Close()
	refusedPol := filepath.Join(t.TempDir(), "refused.toml")
	os.WriteFile(refusedPol, []byte(fmt.Sprintf("version = 1\n[monitor.openclaw]\nhealth_url = %q\ntimeout = \"500ms\"\n", refusedURL)), 0o600)

	cases := []struct {
		mode, pol, outcome, reason string
		status                     int
	}{
		{"ok", pol, "ok", "ok", 200},
		{"500", pol, "critical", "http_status", 500},
		{"redirect", pol, "critical", "redirect", 302},
		{"slow", pol, "critical", "timeout", 0},
		{"ok", refusedPol, "critical", "refused", 0},
	}
	for _, c := range cases {
		f.mode.Store(c.mode)
		before := f.requests.Load()
		r := e.run("status", "--json", "--policy", c.pol)
		if r.code != 0 {
			t.Fatalf("%s: exit %d %s", c.mode, r.code, r.stderr)
		}
		var d probeDoc
		if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
			t.Fatal(err)
		}
		p := d.Sample.Probe
		if p == nil || p.Outcome != c.outcome || p.Reason != c.reason || p.HTTPStatus != c.status || p.Timeout != 0.5 {
			t.Fatalf("%s/%s: probe = %+v", c.mode, c.reason, p)
		}
		wantState := map[string]string{"ok": "ok", "critical": "critical"}[c.outcome]
		if d.States["probe"]["state"] != wantState {
			t.Fatalf("%s: probe state = %v", c.mode, d.States["probe"])
		}
		if c.pol == pol {
			if got := f.requests.Load() - before; got != 1 {
				t.Fatalf("%s: %d requests, want exactly 1 (no redirect followed)", c.mode, got)
			}
		}
		if strings.Contains(r.stdout+r.stderr, probeSecret) {
			t.Fatalf("%s: response body leaked into output", c.mode)
		}
	}
	f.mu.Lock()
	for _, h := range f.headers {
		for _, k := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
			if h.Get(k) != "" {
				t.Fatalf("probe sent %s", k)
			}
		}
	}
	f.mu.Unlock()

	// The output line names the loopback request, address and timeout.
	f.mode.Store("ok")
	r := e.run("status", "--policy", pol)
	if !strings.Contains(r.stdout, "GATEWAY   loopback GET "+url+" (timeout 500ms): ok, HTTP 200") || strings.Contains(r.stdout, probeSecret) {
		t.Fatalf("status text:\n%s", r.stdout)
	}

	// History: outcome, status, latency and a fixed reason only.
	sd := stateDir(t)
	for _, mode := range []string{"ok", "500"} {
		f.mode.Store(mode)
		if r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol); r.code != 0 || strings.Contains(r.stdout, probeSecret) {
			t.Fatalf("watch %s: %d %s %s", mode, r.code, r.stdout, r.stderr)
		}
	}
	recs := historyRecords(t, sd)
	if len(recs) != 2 {
		t.Fatalf("records = %d", len(recs))
	}
	for _, m := range recs {
		s := m["sample"].(map[string]any)
		p, ok := s["probe"].(map[string]any)
		if !ok {
			t.Fatalf("record without probe: %v", s)
		}
		for k := range p {
			switch k {
			case "outcome", "http_status", "latency", "reason":
			default:
				t.Fatalf("recorded probe has field %q: %v", k, p)
			}
		}
	}
	filepath.WalkDir(filepath.Join(sd, "samples"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			for _, bad := range []string{probeSecret, f.addr, "healthy", "internal error", "127.0.0.1"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("history %s contains %q", filepath.Base(p), bad)
				}
			}
		}
		return nil
	})
}

// T053 / SC-003: an invalid probe address fails at policy load with exit 4,
// without echoing credentials, and the server receives no request.
func TestProbeInvalidAddressRefused(t *testing.T) {
	e := newEnv(t)
	f := newProbeFixture(t)
	_, port, _ := net.SplitHostPort(f.addr)
	for _, raw := range []string{
		"https://127.0.0.1:" + port + "/healthz",
		"http://127.0.0.2:" + port + "/healthz",
		"http://0.0.0.0:" + port + "/healthz",
		"http://[::ffff:127.0.0.1]:" + port + "/healthz",
		"http://127.0.0.1/healthz",
		"http://admin:" + probeSecret + "@127.0.0.1:" + port + "/healthz",
		"http://127.0.0.1:" + port + "/healthz?token=" + probeSecret,
		"http://127.0.0.1:" + port + "/healthz#x",
		"http://127.0.0.1:" + port + "/metrics",
	} {
		pol := e.writePolicy(fmt.Sprintf("version = 1\n[monitor.openclaw]\nhealth_url = %q\n", raw))
		for _, cmd := range [][]string{{"status"}, {"watch", "--count", "1", "--state-dir", stateDir(t)}} {
			r := e.run(append(cmd, "--policy", pol)...)
			if r.code != 4 {
				t.Fatalf("%s %s: exit %d, want 4", cmd[0], raw, r.code)
			}
			if strings.Contains(r.stdout+r.stderr, probeSecret) || strings.Contains(r.stderr, "admin") {
				t.Fatalf("%s: error echoes credentials or query: %s", raw, r.stderr)
			}
		}
	}
	if n := f.requests.Load(); n != 0 {
		t.Fatalf("the fixture server received %d requests", n)
	}
}
