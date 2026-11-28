package policy

import (
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/taxonomy"
)

func mustParse(t *testing.T, src string) *Policy {
	t.Helper()
	p, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, src)
	}
	return p
}

func TestCleanupDefaults(t *testing.T) {
	p := Default()
	c := p.Cleanup
	if c.StabilityWindow != 30*time.Second || c.StabilitySamples != 3 || c.ApplyWindow != 5*time.Second ||
		c.ApplySamples != 2 || c.Wait != 10*time.Second || c.PlanExpiry != 15*time.Minute {
		t.Fatalf("bad cleanup defaults: %+v", c)
	}
	if c.RunawayRSSMiB != 4096 || c.RunawayCPUPercent != 90 || c.RunawayOpenFiles != 4096 {
		t.Fatalf("bad runaway defaults: %+v", c)
	}
	for _, cat := range AllCategories {
		cp := p.CategoryPolicy(cat)
		if cp.Mode != ModeReport || cp.Escalation {
			t.Fatalf("category %s default = %+v, want report/no escalation", cat, cp)
		}
	}
	// A file that omits [cleanup] gets the same defaults.
	q := mustParse(t, "version = 1\n")
	if q.Fingerprint() != p.Fingerprint() {
		t.Fatal("omitted [cleanup] must equal defaults")
	}
}

func TestCleanupValidFile(t *testing.T) {
	p := mustParse(t, `version = 1
[sampling]
idle_cpu_percent = 5.0
[cleanup]
stability_window = "2s"
stability_samples = 2
apply_window = "1s"
apply_samples = 2
wait = "3s"
plan_expiry = "2m"
[cleanup.runaway]
rss_mib = 128
cpu_percent = 150.5
open_files = 64
[cleanup.category.orphans]
mode = "apply"
escalation = true
[cleanup.category.dev-servers]
mode = "plan"
`)
	c := p.Cleanup
	if c.StabilityWindow != 2*time.Second || c.StabilitySamples != 2 || c.ApplyWindow != time.Second ||
		c.Wait != 3*time.Second || c.PlanExpiry != 2*time.Minute || c.RunawayRSSMiB != 128 ||
		c.RunawayCPUPercent != 150.5 || c.RunawayOpenFiles != 64 {
		t.Fatalf("parsed cleanup = %+v", c)
	}
	if cp := p.CategoryPolicy(CategoryOrphans); cp.Mode != ModeApply || !cp.Escalation {
		t.Fatalf("orphans = %+v", cp)
	}
	if cp := p.CategoryPolicy(CategoryDevServers); cp.Mode != ModePlan || cp.Escalation {
		t.Fatalf("dev-servers = %+v", cp)
	}
	if cp := p.CategoryPolicy(CategoryBrowsers); cp.Mode != ModeReport {
		t.Fatalf("unlisted browsers = %+v", cp)
	}
}

func TestCleanupBounds(t *testing.T) {
	base := "version = 1\n[sampling]\nidle_cpu_percent = 5.0\n"
	cases := []struct {
		name, body string
		ok         bool
	}{
		{"stability_window min", "[cleanup]\nstability_window = \"1s\"\nstability_samples = 2\n", true},
		{"stability_window below", "[cleanup]\nstability_window = \"999ms\"\nstability_samples = 2\n", false},
		{"stability_window max", "[cleanup]\nstability_window = \"10m\"\n", true},
		{"stability_window above", "[cleanup]\nstability_window = \"10m1s\"\n", false},
		{"stability_samples below", "[cleanup]\nstability_samples = 1\n", false},
		{"stability_samples max", "[cleanup]\nstability_samples = 10\n", true},
		{"stability_samples above", "[cleanup]\nstability_samples = 11\n", false},
		{"apply_window below", "[cleanup]\napply_window = \"500ms\"\n", false},
		{"apply_window max", "[cleanup]\napply_window = \"60s\"\n", true},
		{"apply_window above", "[cleanup]\napply_window = \"61s\"\n", false},
		{"apply_samples below", "[cleanup]\napply_samples = 1\n", false},
		{"apply_samples max", "[cleanup]\napply_samples = 5\n", true},
		{"apply_samples above", "[cleanup]\napply_samples = 6\n", false},
		{"wait min", "[cleanup]\nwait = \"1s\"\n", true},
		{"wait below", "[cleanup]\nwait = \"999ms\"\n", false},
		{"wait above", "[cleanup]\nwait = \"121s\"\n", false},
		{"plan_expiry below", "[cleanup]\nplan_expiry = \"59s\"\n", false},
		{"plan_expiry max", "[cleanup]\nplan_expiry = \"24h\"\n", true},
		{"plan_expiry above", "[cleanup]\nplan_expiry = \"24h1s\"\n", false},
		{"rss below", "[cleanup.runaway]\nrss_mib = 63\n", false},
		{"rss above", "[cleanup.runaway]\nrss_mib = 1048577\n", false},
		{"cpu below", "[cleanup.runaway]\ncpu_percent = 0.5\n", false},
		{"cpu max", "[cleanup.runaway]\ncpu_percent = 6400.0\n", true},
		{"cpu above", "[cleanup.runaway]\ncpu_percent = 6400.5\n", false},
		{"open_files below", "[cleanup.runaway]\nopen_files = 15\n", false},
		{"open_files above", "[cleanup.runaway]\nopen_files = 1048577\n", false},
		{"bad duration", "[cleanup]\nwait = \"soon\"\n", false},
		{"unknown key", "[cleanup]\nturbo = true\n", false},
		{"unknown runaway key", "[cleanup.runaway]\nthreads = 4\n", false},
		{"unknown category", "[cleanup.category.databases]\nmode = \"apply\"\n", false},
		{"unknown category key", "[cleanup.category.orphans]\nforce = true\n", false},
		{"bad mode", "[cleanup.category.orphans]\nmode = \"auto\"\n", false},
		{"empty mode", "[cleanup.category.orphans]\nmode = \"\"\n", false},
		{"mode off", "[cleanup.category.orphans]\nmode = \"off\"\n", true},
	}
	for _, tc := range cases {
		_, err := Parse([]byte(base + tc.body))
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

// Each sample window (window/samples) must resolve the idle threshold.
func TestCleanupSampleWindowRule(t *testing.T) {
	// At the default 1% idle threshold a sample window must be >= 1s.
	if _, err := Parse([]byte("version = 1\n[cleanup]\nstability_window = \"2s\"\nstability_samples = 3\n")); err == nil ||
		!strings.Contains(err.Error(), "stability") {
		t.Fatalf("2s/3 at 1%% idle must fail, got %v", err)
	}
	if _, err := Parse([]byte("version = 1\n[cleanup]\nstability_window = \"3s\"\nstability_samples = 3\n")); err != nil {
		t.Fatalf("3s/3 at 1%% idle must pass: %v", err)
	}
	if _, err := Parse([]byte("version = 1\n[cleanup]\napply_window = \"1s\"\napply_samples = 2\n")); err == nil ||
		!strings.Contains(err.Error(), "apply") {
		t.Fatalf("1s/2 apply at 1%% idle must fail, got %v", err)
	}
}

func TestFingerprintSensitivity(t *testing.T) {
	base := `version = 1
[sampling]
idle_cpu_percent = 5.0
[classify]
grace_period = "30s"
[cleanup]
wait = "10s"
[cleanup.category.orphans]
mode = "plan"
[[protect]]
name = "a"
executable = "/x/a"
reason = "r"
[[override]]
name = "o"
unprotect_class = "multiplexer"
reason = "r"
`
	fp := mustParse(t, base).Fingerprint()
	if len(fp) != 64 || strings.Trim(fp, "0123456789abcdef") != "" {
		t.Fatalf("fingerprint %q is not 64 lowercase hex", fp)
	}
	if again := mustParse(t, base).Fingerprint(); again != fp {
		t.Fatal("fingerprint not stable across reloads")
	}
	p := mustParse(t, base)
	p.Source = "/elsewhere/policy.toml"
	if p.Fingerprint() != fp {
		t.Fatal("Source must not affect the fingerprint")
	}
	changes := map[string][2]string{
		"window":      {`idle_cpu_percent = 5.0`, "idle_cpu_percent = 5.0\nwindow = \"2s\""},
		"idle":        {`idle_cpu_percent = 5.0`, `idle_cpu_percent = 4.0`},
		"grace":       {`grace_period = "30s"`, `grace_period = "31s"`},
		"wait":        {`wait = "10s"`, `wait = "11s"`},
		"mode":        {`mode = "plan"`, `mode = "apply"`},
		"escalation":  {`mode = "plan"`, "mode = \"plan\"\nescalation = true"},
		"protect":     {`executable = "/x/a"`, `executable = "/x/b"`},
		"override":    {`unprotect_class = "multiplexer"`, `unprotect_class = "runtime"`},
		"runaway rss": {`wait = "10s"`, "wait = \"10s\"\n[cleanup.runaway]\nrss_mib = 100"},
	}
	for name, ch := range changes {
		src := strings.Replace(base, ch[0], ch[1], 1)
		if src == base {
			t.Fatalf("%s: replacement did not apply", name)
		}
		if mustParse(t, src).Fingerprint() == fp {
			t.Errorf("%s: fingerprint did not change", name)
		}
	}
}

func TestCategoryOf(t *testing.T) {
	cases := []struct {
		role taxonomy.Role
		tree Category
		want Category
		ok   bool
	}{
		{taxonomy.RoleSubprocess, "", CategoryOrphans, true},
		{taxonomy.RoleHelper, "", CategoryOrphans, true},
		{taxonomy.RoleMCPServer, "", CategoryOrphans, true},
		{taxonomy.RoleBrowser, "", CategoryBrowsers, true},
		{taxonomy.RoleDevServer, "", CategoryDevServers, true},
		{taxonomy.RoleNone, CategoryBrowsers, CategoryBrowsers, true},
		{taxonomy.RoleNone, "", "", false},
		{taxonomy.RoleSession, CategoryOrphans, "", false},
		{taxonomy.RoleGateway, "", "", false},
		{taxonomy.RoleMultiplexer, "", "", false},
		{taxonomy.RoleRuntime, "", "", false},
		{taxonomy.RoleTerminal, "", "", false},
	}
	for _, tc := range cases {
		got, ok := CategoryOf(tc.role, tc.tree)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CategoryOf(%s,%q) = %q,%v want %q,%v", tc.role, tc.tree, got, ok, tc.want, tc.ok)
		}
	}
}

func TestModeAtLeast(t *testing.T) {
	order := []Mode{ModeOff, ModeReport, ModePlan, ModeApply}
	for i, a := range order {
		for j, b := range order {
			if got := a.AtLeast(b); got != (i >= j) {
				t.Errorf("%s.AtLeast(%s) = %v", a, b, got)
			}
		}
	}
	if Mode("bogus").AtLeast(ModeOff) {
		t.Error("unknown mode must never satisfy AtLeast")
	}
}
