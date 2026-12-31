package policy

import (
	"strings"
	"testing"
	"time"
)

// T043: [[monitor.growth]] and the growth keys (FR-031, FR-032).
func TestGrowthDefaults(t *testing.T) {
	p, err := parseMon(t, "")
	if err != nil {
		t.Fatal(err)
	}
	m := p.Monitor
	if m.GrowthInterval != 6*time.Hour || m.GrowthTimeout != 60*time.Second || m.Growers != 3 {
		t.Fatalf("growth defaults = %s %s %d", m.GrowthInterval, m.GrowthTimeout, m.Growers)
	}
	if len(m.Growth) != 0 {
		t.Fatalf("default growth targets = %v (there are none)", m.Growth)
	}
	if m.OpenClaw != nil {
		t.Fatalf("probe configured by default: %+v", m.OpenClaw)
	}
}

func TestGrowthTargets(t *testing.T) {
	p, err := parseMon(t, `[monitor]
growth_interval = "1h"
growth_timeout = "1s"
growers = 20
[[monitor.growth]]
label = "caches"
path = "~/Library/Caches"
pattern = "*"
[[monitor.growth]]
label = "build.out-2"
path = "/var/tmp/x/"
pattern = "node_*_cache"
alert_gib = 0.001
`)
	if err != nil {
		t.Fatal(err)
	}
	p.ExpandHome("/Users/u")
	m := p.Monitor
	if m.GrowthInterval != time.Hour || m.GrowthTimeout != time.Second || m.Growers != 20 {
		t.Fatalf("growth keys = %s %s %d", m.GrowthInterval, m.GrowthTimeout, m.Growers)
	}
	if len(m.Growth) != 2 {
		t.Fatalf("targets = %+v", m.Growth)
	}
	g0, g1 := m.Growth[0], m.Growth[1]
	if g0.Label != "caches" || g0.Path != "/Users/u/Library/Caches" || g0.Pattern != "*" || g0.AlertSize != 5<<30 {
		t.Fatalf("target 0 = %+v", g0)
	}
	if g1.Label != "build.out-2" || g1.Path != "/var/tmp/x" || g1.Pattern != "node_*_cache" || g1.AlertSize != 1073741 {
		t.Fatalf("target 1 = %+v", g1)
	}
	nd := strings.Join(m.NonDefault(), ",")
	for _, want := range []string{"growth_interval=1h0m0s", "growth_timeout=1s", "growers=20", "growth=caches", "growth=build.out-2"} {
		if !strings.Contains(nd, want) {
			t.Errorf("non-default %q lacks %q", nd, want)
		}
	}
}

func TestGrowthRejected(t *testing.T) {
	long := strings.Repeat("a", 65)
	for _, b := range []string{
		"[monitor]\ngrowth_interval = \"59m\"",
		"[monitor]\ngrowth_interval = \"169h\"",
		"[monitor]\ngrowth_timeout = \"999ms\"",
		"[monitor]\ngrowth_timeout = \"16m\"",
		"[monitor]\ngrowers = 0",
		"[monitor]\ngrowers = 21",
		// labels
		"[[monitor.growth]]\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"\"\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"" + long + "\"\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"a b\"\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"a/b\"\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"a\\u001b[31m\"\npath = \"/x\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/a\"\n[[monitor.growth]]\nlabel = \"x\"\npath = \"/b\"",
		// paths
		"[[monitor.growth]]\nlabel = \"x\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"relative\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/a/../b\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"~/../b\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"~bob/b\"",
		// patterns: one component, "*" the only wildcard
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"a/b\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"a?\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"[ab]\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"a\\\\*\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"..\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \".\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\npattern = \"a\\u0000\"",
		// alert size
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\nalert_gib = 0.0009",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\nalert_gib = 102401",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\nalert_gib = nan",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/x\"\nalert_gib = -1",
	} {
		if _, err := parseMon(t, b); err == nil {
			t.Errorf("accepted invalid growth policy:\n%s", b)
		}
	}
}

// T050: [monitor.openclaw] address rules (FR-034, SC-003).
func TestOpenClawAccepted(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:9000/healthz":  "http://127.0.0.1:9000/healthz",
		"http://[::1]:18789/readyz":      "http://[::1]:18789/readyz",
		"http://localhost:65535/healthz": "http://127.0.0.1:65535/healthz",
	} {
		p, err := parseMon(t, "[monitor.openclaw]\nhealth_url = \""+raw+"\"\n")
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		oc := p.Monitor.OpenClaw
		if oc == nil || oc.URL != want || oc.Timeout != 2*time.Second {
			t.Errorf("%s: openclaw = %+v, want %s with 2s", raw, oc, want)
		}
		if nd := strings.Join(p.Monitor.NonDefault(), ","); !strings.Contains(nd, "openclaw="+want) {
			t.Errorf("non-default %q lacks the probe", nd)
		}
	}
	p, err := parseMon(t, "[monitor.openclaw]\nhealth_url = \"http://127.0.0.1:1/healthz\"\ntimeout = \"100ms\"\n")
	if err != nil || p.Monitor.OpenClaw.Timeout != 100*time.Millisecond {
		t.Fatalf("100ms timeout: %v %+v", err, p)
	}
	if p, err = parseMon(t, "[monitor.openclaw]\nhealth_url = \"http://127.0.0.1:1/healthz\"\ntimeout = \"10s\"\n"); err != nil || p.Monitor.OpenClaw.Timeout != 10*time.Second {
		t.Fatalf("10s timeout: %v", err)
	}
}

func TestOpenClawRejected(t *testing.T) {
	for _, raw := range []string{
		"https://127.0.0.1:9000/healthz",
		"HTTP://127.0.0.1:9000/healthz",
		"ftp://127.0.0.1:9000/healthz",
		"http://127.0.0.2:9000/healthz",
		"http://0.0.0.0:9000/healthz",
		"http://10.0.0.1:9000/healthz",
		"http://example.com:9000/healthz",
		"http://gateway.local:9000/healthz",
		"http://[::ffff:127.0.0.1]:9000/healthz",
		"http://[::1%25lo0]:9000/healthz",
		"http://[0:0:0:0:0:0:0:1]:9000/healthz", // only the literal [::1] (FR-034)
		"http://[::0:1]:9000/healthz",
		"http://[0::1]:9000/healthz",
		"http://127.1:9000/healthz",
		"http://0177.0.0.1:9000/healthz",
		"http://2130706433:9000/healthz",
		"http://127.0.0.1/healthz",
		"http://127.0.0.1:/healthz",
		"http://127.0.0.1:0/healthz",
		"http://127.0.0.1:65536/healthz",
		"http://127.0.0.1:9000/healthz?x=1",
		"http://127.0.0.1:9000/healthz?",
		"http://127.0.0.1:9000/healthz#frag",
		"http://127.0.0.1:9000/",
		"http://127.0.0.1:9000",
		"http://127.0.0.1:9000/health",
		"http://127.0.0.1:9000/healthz/",
		"http://127.0.0.1:9000/%68ealthz",
		"http://127.0.0.1:9000/api/healthz",
		"127.0.0.1:9000/healthz",
		"//127.0.0.1:9000/healthz",
		"",
	} {
		if _, err := parseMon(t, "[monitor.openclaw]\nhealth_url = \""+raw+"\"\n"); err == nil {
			t.Errorf("accepted probe address %q", raw)
		}
	}
	for _, b := range []string{
		"[monitor.openclaw]\ntimeout = \"2s\"",
		"[monitor.openclaw]\nhealth_url = \"http://127.0.0.1:9000/healthz\"\ntimeout = \"99ms\"",
		"[monitor.openclaw]\nhealth_url = \"http://127.0.0.1:9000/healthz\"\ntimeout = \"11s\"",
	} {
		if _, err := parseMon(t, b); err == nil {
			t.Errorf("accepted invalid probe policy:\n%s", b)
		}
	}
}

// Userinfo is rejected and never echoed (FR-034).
func TestOpenClawCredentialsNotEchoed(t *testing.T) {
	for _, raw := range []string{
		"http://admin:hunter2secret@127.0.0.1:9000/healthz",
		"http://hunter2secret@127.0.0.1:9000/healthz",
		"http://admin:hunter2secret@127.0.0.1:9000/healthz?token=hunter2secret",
		"http://admin:hunter2secret@[::1/healthz",
	} {
		_, err := parseMon(t, "[monitor.openclaw]\nhealth_url = \""+raw+"\"\n")
		if err == nil {
			t.Errorf("accepted %q", raw)
			continue
		}
		if strings.Contains(err.Error(), "hunter2secret") || strings.Contains(err.Error(), "admin") {
			t.Errorf("error echoes credentials: %v", err)
		}
	}
}

// Retention must keep the previous growth measurement, the latest one's
// baseline, until the next measurement replaces it: at least twice
// growth_interval when growth targets are configured.
func TestGrowthIntervalWithinRetention(t *testing.T) {
	target := "\n[[monitor.growth]]\nlabel = \"a\"\npath = \"/var/tmp/a\"\n"
	if _, err := parseMon(t, "[monitor]\nretention = \"48h\"\ngrowth_interval = \"168h\""+target); err == nil ||
		!strings.Contains(err.Error(), "growth_interval") {
		t.Fatalf("retention 48h with growth_interval 168h: err = %v", err)
	}
	if _, err := parseMon(t, "[monitor]\nretention = \"48h\"\ngrowth_interval = \"25h\""+target); err == nil {
		t.Fatal("retention 48h with growth_interval 25h accepted")
	}
	for _, ok := range []string{
		"[monitor]\nretention = \"48h\"\ngrowth_interval = \"24h\"" + target,
		"[monitor]\nretention = \"336h\"\ngrowth_interval = \"168h\"" + target,
		"[monitor]\nretention = \"48h\"\ngrowth_interval = \"168h\"", // no targets: unused
		target,
	} {
		if _, err := parseMon(t, ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

func TestLossPolicy(t *testing.T) {
	const src = "[[monitor.loss]]\npath='~/private-marker'\nkind='build'\n"
	p := mustParse(t, "version = 1\n"+src)
	p.ExpandHome("/fixture")
	if p.Monitor.Loss[0].Path != "/fixture/private-marker" || strings.Contains(strings.Join(p.Monitor.NonDefault(), " "), "private-marker") {
		t.Fatal("scope expansion or disclosure")
	}
	for _, bad := range []string{strings.Repeat(src, 9), strings.Replace(src, "build", "untrusted", 1), strings.Replace(src, "~/", "../", 1)} {
		if _, err := Parse([]byte("version = 1\n" + bad)); err == nil {
			t.Fatal("accepted invalid loss scope")
		}
	}
}

func TestAmbiguousLossTargets(t *testing.T) {
	const target = "[[monitor.loss]]\npath='/fixture/a'\nkind='build'\n"
	for _, src := range []string{
		target + "PATH='/fixture/b'",
		target + "KiNd='cache'",
		target + "'Kind'='cache'",
		target + "[[monitor.LOSS]]\npath='/fixture/b'\nkind='cache'",
		target + "[[Monitor.loss]]\npath='/fixture/b'\nkind='cache'",
		"monitor.loss=[{path='/fixture/a',Path='/fixture/b',kind='build'}]",
	} {
		if p, err := Parse([]byte("version=1\n" + src)); err == nil || p != nil {
			t.Errorf("accepted ambiguous target %q", src)
		}
	}
	mustParse(t, "version=1\n"+target+"[[monitor.loss]]\nPATH='/fixture/b'\nKIND='cache'")
}
