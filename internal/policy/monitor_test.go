package policy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func parseMon(t *testing.T, body string) (*Policy, error) {
	t.Helper()
	return Parse([]byte("version = 1\n" + body))
}

func TestMonitorDefaults(t *testing.T) {
	p, err := parseMon(t, "")
	if err != nil {
		t.Fatal(err)
	}
	m := p.Monitor
	if m.Interval != time.Minute || m.SampleBudget != 10*time.Second || m.Retention != 336*time.Hour ||
		m.HistoryCap != 64<<20 || m.RateWindow != time.Hour || m.ClearSamples != 2 || m.RecoveryMargin != 0.10 ||
		m.Cooldown != time.Hour || m.Persistence != 15*time.Minute || m.MaxGap != 5*time.Minute ||
		m.Top != 5 || m.FDCap != 100 {
		t.Fatalf("defaults = %+v", m)
	}
	th := m.Thresholds
	if th.LoadPerCPUWarning != 2.0 || th.LoadPerCPUCritical != 4.0 || th.MemoryAvailableWarning != 0.10 ||
		th.MemoryAvailableCritical != 0.05 || th.MemoryCompressedShare != 0.50 || th.SwapUsedShare != 0.50 ||
		th.WiredShareWarning != 0.50 || th.FSFreeWarning != 0.15 || th.FSFreeCritical != 0.05 ||
		th.TimeToFullWarning != 24*time.Hour || th.TimeToFullCritical != 6*time.Hour ||
		th.OpenFilesWarning != 0.80 || th.OpenFilesCritical != 0.95 {
		t.Fatalf("threshold defaults = %+v", th)
	}
	if len(m.Filesystems) != 0 {
		t.Fatalf("default extra filesystems = %v (home is implicit)", m.Filesystems)
	}
	if len(m.NonDefault()) != 0 {
		t.Fatalf("non-default settings on defaults: %v", m.NonDefault())
	}
}

func TestMonitorBoundsAndOrdering(t *testing.T) {
	bad := []string{
		"[monitor]\ninterval = \"5s\"",
		"[monitor]\ninterval = \"2h\"",
		"[monitor]\nsample_budget = \"1s\"",
		"[monitor]\nretention = \"24h\"",
		"[monitor]\nretention = \"2161h\"",
		"[monitor]\nhistory_cap_mib = 0",
		"[monitor]\nhistory_cap_mib = 1025",
		"[monitor]\nrate_window = \"1m\"",
		"[monitor]\nclear_samples = 0",
		"[monitor]\nclear_samples = 11",
		"[monitor]\nrecovery_margin = 0.6",
		"[monitor]\nrecovery_margin = -0.1",
		"[monitor]\ncooldown = \"25h\"",
		"[monitor]\npersistence = \"30s\"",
		"[monitor]\nmax_gap = \"5s\"",
		"[monitor]\npersistence = \"2m\"\nmax_gap = \"3m\"", // max_gap > persistence
		"[monitor]\ninterval = \"forever\"",
		"[monitor]\ntop = 0",
		"[monitor]\ntop = 51",
		"[monitor]\nfd_cap = -1",
		"[monitor]\nfd_cap = 1001",
		"[monitor.thresholds]\nload_per_cpu_warning = 5.0",      // warning >= critical (4.0)
		"[monitor.thresholds]\nmemory_available_critical = 0.2", // critical >= warning (0.10)
		"[monitor.thresholds]\nfs_free_warning = 1.5",
		"[monitor.thresholds]\ntime_to_full_critical = \"48h\"", // critical >= warning (24h)
		"[monitor.thresholds]\nopen_files_warning = 0.99",       // warning >= critical (0.95)
		"[monitor.thresholds]\nswap_used_share = 5.0",
		"[monitor.thresholds]\nwired_share_warning = nan",
	}
	for _, b := range bad {
		if _, err := parseMon(t, b); err == nil {
			t.Errorf("accepted invalid policy:\n%s", b)
		}
	}
	p, err := parseMon(t, "[monitor]\ninterval = \"10s\"\ncooldown = \"0s\"\n[monitor.thresholds]\nload_per_cpu_warning = 1.5\nload_per_cpu_critical = 3\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Monitor.Interval != 10*time.Second || p.Monitor.Thresholds.LoadPerCPUWarning != 1.5 || p.Monitor.Thresholds.LoadPerCPUCritical != 3 {
		t.Fatalf("monitor = %+v", p.Monitor)
	}
	nd := strings.Join(p.Monitor.NonDefault(), ";")
	for _, want := range []string{"interval=10s", "cooldown=0s", "load_per_cpu_warning=1.5", "load_per_cpu_critical=3"} {
		if !strings.Contains(nd, want) {
			t.Errorf("non-default settings %q missing %q", nd, want)
		}
	}
}

// Keys of later increments are unknown until they land: a policy using them
// fails closed.
func TestMonitorUnknownKeysRejected(t *testing.T) {
	for _, b := range []string{
		"[monitor]\nbogus = 1",
		"[monitor]\ngrowth_interval = \"6h\"",
		"[[monitor.growth]]\nlabel = \"x\"\npath = \"/tmp\"",
		"[monitor.openclaw]\nhealth_url = \"http://127.0.0.1:9000/healthz\"",
		"[[monitor.filesystem]]\npath = \"/tmp\"\ncolour = \"red\"",
	} {
		_, err := parseMon(t, b)
		if err == nil || !strings.Contains(err.Error(), "unknown setting") {
			t.Errorf("policy %q: err = %v, want unknown setting", b, err)
		}
	}
}

func TestMonitorFilesystems(t *testing.T) {
	p, err := parseMon(t, "[[monitor.filesystem]]\npath = \"~/work\"\nfree_bytes_warning = 10485760\nfree_bytes_critical = 2097152\nfill_rate_warning = 5242880\n[[monitor.filesystem]]\npath = \"/Volumes/Data\"\n")
	if err != nil {
		t.Fatal(err)
	}
	p.ExpandHome("/Users/u")
	fs := p.Monitor.Filesystems
	if len(fs) != 2 || fs[0].Path != "/Users/u/work" || fs[1].Path != "/Volumes/Data" {
		t.Fatalf("filesystems = %+v", fs)
	}
	if fs[0].FreeBytesWarning == nil || *fs[0].FreeBytesWarning != 10485760 || *fs[0].FreeBytesCritical != 2097152 || *fs[0].FillRateWarning != 5242880 {
		t.Fatalf("absolute thresholds = %+v", fs[0])
	}
	for _, b := range []string{
		"[[monitor.filesystem]]\npath = \"relative/dir\"",
		"[[monitor.filesystem]]\npath = \"/a/../b\"",
		"[[monitor.filesystem]]\npath = \"~/../etc\"",
		"[[monitor.filesystem]]\npath = \"\"",
		"[[monitor.filesystem]]\npath = \"~bob/x\"",
		"[[monitor.filesystem]]\npath = \"/x\"\nfree_bytes_warning = 2097152\nfree_bytes_critical = 10485760",
		"[[monitor.filesystem]]\npath = \"/x\"\nfree_bytes_warning = 1000",
		"[[monitor.filesystem]]\npath = \"/x\"\nfill_rate_warning = 9007199254740993",
		"[[monitor.filesystem]]\npath = \"/x\"\nfill_rate_warning = 0",
		"[[monitor.filesystem]]\npath = \"/x\"\n[[monitor.filesystem]]\npath = \"/x\"",
	} {
		if _, err := parseMon(t, b); err == nil {
			t.Errorf("accepted invalid filesystem:\n%s", b)
		}
	}
}

// FR-043: monitoring settings are not part of the cleanup fingerprint.
func TestMonitorExcludedFromFingerprint(t *testing.T) {
	base, err := parseMon(t, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{
		"[monitor]\ninterval = \"30s\"",
		"[monitor]\nretention = \"72h\"\nhistory_cap_mib = 8",
		"[monitor.thresholds]\nfs_free_warning = 0.3",
		"[[monitor.filesystem]]\npath = \"/Volumes/Data\"",
	} {
		p, err := parseMon(t, b)
		if err != nil {
			t.Fatal(err)
		}
		if p.Fingerprint() != base.Fingerprint() {
			t.Errorf("fingerprint changed by monitor setting %q", b)
		}
	}
}

// Review pass 1: monitored paths are cleaned before deduplication.
func TestMonitorFilesystemPathsCleaned(t *testing.T) {
	p, err := parseMon(t, "[[monitor.filesystem]]\npath = \"/Volumes//Work/./\"\n[[monitor.filesystem]]\npath = \"~/work/\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if fs := p.Monitor.Filesystems; fs[0].Path != "/Volumes/Work" || fs[1].Path != "~/work" {
		t.Fatalf("paths = %q, %q", fs[0].Path, fs[1].Path)
	}
	if _, err := parseMon(t, "[[monitor.filesystem]]\npath = \"/Volumes/Work\"\n[[monitor.filesystem]]\npath = \"/Volumes/./Work/\"\n"); err == nil ||
		!strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("aliased duplicate accepted: %v", err)
	}
}

// Review pass 6: aliases equal after "~" expansion are rejected at load.
func TestMonitorAliasesAfterExpansionRejected(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory")
	}
	dir := t.TempDir()
	pf := filepath.Join(dir, "policy.toml")
	os.WriteFile(pf, []byte("version = 1\n[[monitor.filesystem]]\npath = \"~/data\"\nfree_bytes_warning = 2097152\n[[monitor.filesystem]]\npath = \""+home+"/data\"\nfree_bytes_critical = 3145728\n"), 0o600)
	if _, err := Load(pf, true); err == nil || !strings.Contains(err.Error(), "same path") {
		t.Fatalf("aliases accepted: %v", err)
	}
}

// Review pass 8: "~" and "~/x" expand correctly when home is "/".
func TestExpandHomeRoot(t *testing.T) {
	p, err := parseMon(t, "[[monitor.filesystem]]\npath = \"~/\"\n[[monitor.filesystem]]\npath = \"~/data\"\n")
	if err != nil {
		t.Fatal(err)
	}
	p.ExpandHome("/")
	if fs := p.Monitor.Filesystems; fs[0].Path != "/" || fs[1].Path != "/data" {
		t.Fatalf("expanded = %q, %q", fs[0].Path, fs[1].Path)
	}
}

// Review pass 14: per-filesystem thresholds appear in effective settings.
func TestNonDefaultListsFSThresholds(t *testing.T) {
	p, err := parseMon(t, "[[monitor.filesystem]]\npath = \"/Volumes/X\"\nfree_bytes_warning = 2097152\nfill_rate_warning = 1048576\n")
	if err != nil {
		t.Fatal(err)
	}
	nd := strings.Join(p.Monitor.NonDefault(), ";")
	if !strings.Contains(nd, "filesystem=/Volumes/X free_bytes_warning=2097152 fill_rate_warning=1048576") {
		t.Fatalf("non-default = %q", nd)
	}
}

// T040: optional kernel-zone thresholds, bounded 1..2^53.
func TestKernelZoneThresholds(t *testing.T) {
	p, err := parseMon(t, "[monitor.thresholds]\nkernel_zone_count_warning = 4000000\nkernel_zone_rate_warning = 20000\n")
	if err != nil || *p.Monitor.Thresholds.KernelZoneCountWarning != 4e6 || *p.Monitor.Thresholds.KernelZoneRateWarning != 20000 {
		t.Fatalf("thresholds = %+v %v", p.Monitor.Thresholds, err)
	}
	for _, b := range []string{"kernel_zone_count_warning = 0", "kernel_zone_rate_warning = 1e20", "kernel_zone_count_warning = nan"} {
		if _, err := parseMon(t, "[monitor.thresholds]\n"+b+"\n"); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
	if d, _ := parseMon(t, ""); d.Monitor.Thresholds.KernelZoneCountWarning != nil {
		t.Fatal("default kernel-zone threshold set")
	}
}

func TestMonitorTopAndFDCap(t *testing.T) {
	p, err := parseMon(t, "[monitor]\ntop = 50\nfd_cap = 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if p.Monitor.Top != 50 || p.Monitor.FDCap != 0 {
		t.Fatalf("top/fd_cap = %d/%d", p.Monitor.Top, p.Monitor.FDCap)
	}
	nd := strings.Join(p.Monitor.NonDefault(), ",")
	if !strings.Contains(nd, "top=50") || !strings.Contains(nd, "fd_cap=0") {
		t.Fatalf("non-default = %s", nd)
	}
}
