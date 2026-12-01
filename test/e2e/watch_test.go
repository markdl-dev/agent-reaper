package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/testfixture"
)

// historyRecords returns the complete lines of every sample segment.
func historyRecords(t *testing.T, sd string) []map[string]any {
	t.Helper()
	dir := filepath.Join(sd, "samples")
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "s-") && e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var out []map[string]any
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > 0 && b[len(b)-1] != '\n' {
			t.Fatalf("%s ends with a partial line", n)
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 1<<20), 1<<21)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Fatalf("%s: unparsable record: %v", n, err)
			}
			out = append(out, m)
		}
	}
	return out
}

func recordTime(t *testing.T, m map[string]any) time.Time {
	t.Helper()
	s, _ := m["sample"].(map[string]any)
	ts, _ := s["time"].(string)
	tm, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		t.Fatalf("record time %q: %v", ts, err)
	}
	return tm
}

// T022 / SC-010 — watch --count 3 records exactly 3 records on interval
// boundaries and exits 0; a log-signals fixture is untouched.
func TestWatchRecordsAndInterrupt(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n")
	logs := t.TempDir()
	_, fx := fixtures(t)
	f := testfixture.Start(t, fx, testfixture.CleanEnv(), "log-signals", "--siglog="+filepath.Join(logs, "f.log"))
	defer f.Stop(t)

	r := e.run("watch", "--interval", "10s", "--count", "3", "--state-dir", sd, "--policy", pol)
	if r.code != 0 {
		t.Fatalf("watch: %d %s", r.code, r.stderr)
	}
	if n := strings.Count(strings.TrimSpace(r.stdout), "\n") + 1; n < 3 {
		t.Fatalf("printed %d lines:\n%s", n, r.stdout)
	}
	recs := historyRecords(t, sd)
	if len(recs) != 3 {
		t.Fatalf("recorded %d records, want 3", len(recs))
	}
	for i := 1; i < len(recs); i++ {
		gap := recordTime(t, recs[i]).Sub(recordTime(t, recs[i-1]))
		if gap < 9*time.Second || gap > 11*time.Second {
			t.Errorf("sample %d started %s after the previous one, want the 10s interval", i, gap)
		}
	}

	// Interrupt during the wait and during sampling.
	for _, delay := range []time.Duration{3 * time.Second, 300 * time.Millisecond} {
		sd2 := stateDir(t)
		cmd := exec.Command(binary, "watch", "--interval", "10s", "--state-dir", sd2, "--policy", pol)
		cmd.Env = e.vars()
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(delay)
		sent := time.Now()
		cmd.Process.Signal(os.Interrupt)
		err := cmd.Wait()
		if err != nil {
			t.Fatalf("interrupt after %s: %v", delay, err)
		}
		if time.Since(sent) > 1500*time.Millisecond {
			t.Fatalf("interrupt took %s", time.Since(sent))
		}
		historyRecords(t, sd2) // fails on a partial line
		// No surviving child in the process group.
		if out, _ := exec.Command("/usr/bin/pgrep", "-g", itoa(cmd.Process.Pid)).Output(); strings.TrimSpace(string(out)) != "" {
			t.Fatalf("children survived the interrupt: %s", out)
		}
	}
	if !f.Alive() {
		t.Fatal("fixture died")
	}
	assertNoSignals(t, map[string]string{"f": filepath.Join(logs, "f.log")})
}

// T022 — a busy lock: the sample is printed, not recorded, exit 0.
func TestWatchLockBusy(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n")
	d, err := state.Open(sd, false)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	lock.Release()
	if r.code != 0 || !strings.Contains(r.stdout, "not recorded") || !strings.Contains(r.stdout, "busy") {
		t.Fatalf("watch with busy lock: %d\n%s\n%s", r.code, r.stdout, r.stderr)
	}
	if _, err := os.Lstat(filepath.Join(sd, "samples")); !os.IsNotExist(err) {
		t.Fatal("history created while the lock was busy")
	}
}

// T022 / SC-002 — watch writes only inside samples/ (plus the lock), and
// deletes only expired segments; neighbours and look-alikes survive. A
// look-alike segment that fails its checks stops recording: nothing is
// written or deleted (constitution v1.2.0 Principle I).
func TestWatchWriteScope(t *testing.T) {
	write := func(p, s string) {
		os.WriteFile(p, []byte(s), 0o600)
		os.Chmod(p, 0o600)
	}
	setup := func(t *testing.T) (e *env, sd, samples, outside, pol string) {
		e = newEnv(t)
		sd = stateDir(t)
		pol = e.writePolicy("version = 1\n")
		samples = filepath.Join(sd, "samples")
		os.Mkdir(samples, 0o700)
		write(filepath.Join(sd, "audit.jsonl"), "ledger\n")
		os.Mkdir(filepath.Join(sd, "plans"), 0o700)
		write(filepath.Join(sd, "plans", "p.json"), "{}\n")
		write(filepath.Join(samples, "s-20200101-0001.jsonl"), "") // expired (empty: no damaged records)
		write(filepath.Join(samples, "notes.txt"), "keep\n")       // not a segment
		outside = filepath.Join(t.TempDir(), "outside")
		write(outside, "outside\n")
		return
	}
	listing := func(dir string) string {
		ents, _ := os.ReadDir(dir)
		var got []string
		for _, en := range ents {
			got = append(got, en.Name())
		}
		return strings.Join(got, ",")
	}
	unchanged := func(t *testing.T, sd, outside string) {
		for p, want := range map[string]string{filepath.Join(sd, "audit.jsonl"): "ledger\n", filepath.Join(sd, "plans", "p.json"): "{}\n", outside: "outside\n"} {
			if b, err := os.ReadFile(p); err != nil || string(b) != want {
				t.Errorf("%s changed: %q %v", p, b, err)
			}
		}
	}

	t.Run("prunes only expired segments", func(t *testing.T) {
		e, sd, samples, outside, pol := setup(t)
		home, sentinel := tree(t, e.home), tree(t, filepath.Dir(outside))
		if r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol); r.code != 0 || strings.Contains(r.stdout, "not recorded") {
			t.Fatalf("watch: %d %s %s", r.code, r.stdout, r.stderr)
		}
		got := listing(samples)
		if strings.Contains(got, "s-20200101-0001.jsonl") || !strings.Contains(got, "notes.txt") {
			t.Errorf("samples/ = %s", got)
		}
		if len(historyRecords(t, sd)) != 1 {
			t.Error("expected one new record")
		}
		unchanged(t, sd, outside)
		if tree(t, e.home) != home || tree(t, filepath.Dir(outside)) != sentinel {
			t.Error("watch changed files outside the state directory")
		}
	})

	t.Run("look-alike symlink stops recording", func(t *testing.T) {
		e, sd, samples, outside, pol := setup(t)
		os.Symlink(outside, filepath.Join(samples, "s-20200102-0001.jsonl"))
		before := listing(samples)
		r := e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol)
		if r.code != 0 || !strings.Contains(r.stdout, "not recorded") {
			t.Fatalf("watch: %d %s %s", r.code, r.stdout, r.stderr)
		}
		if got := listing(samples); got != before {
			t.Errorf("samples/ changed from %s to %s", before, got)
		}
		unchanged(t, sd, outside)
	})
}

// T026 / SC-003 — no network with default policy.
func TestNoNetworkByDefault(t *testing.T) {
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var conns atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns.Add(1)
			c.Close()
		}
	}()
	if r := e.run("status", "--state-dir", sd, "--policy", pol); r.code != 0 {
		t.Fatal(r.stderr)
	}
	cmd := exec.Command(binary, "watch", "--count", "2", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	cmd.Env = e.vars()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if darwin() {
		time.Sleep(2 * time.Second)
		out, _ := exec.Command("/usr/sbin/lsof", "-n", "-P", "-a", "-i", "-p", itoa(cmd.Process.Pid)).Output()
		if strings.TrimSpace(string(out)) != "" {
			t.Errorf("watch holds network sockets:\n%s", out)
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 0 {
		t.Fatalf("%d connections reached the loopback listener", n)
	}
}

// T026 / SC-008 (host part) — planted secret-shaped strings in paths never
// appear in output or history.
func TestMonitorRedaction(t *testing.T) {
	e := newEnv(t)
	const secret = "ghp_" + "Zx9Kq2LmN8pR4sT6vW1yB3dF5hJ7kM0nQ2rS"
	secretDir := filepath.Join(e.home, secret)
	if err := os.Mkdir(secretDir, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "x-"+secret)
	os.Mkdir(root, 0o700)
	sd := filepath.Join(root, "state")
	os.Mkdir(sd, 0o700)
	pol := e.writePolicy("version = 1\n[[monitor.filesystem]]\npath = \"" + secretDir + "\"\n")
	outs := []result{
		e.run("watch", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol),
		e.run("watch", "--json", "--count", "1", "--interval", "10s", "--state-dir", sd, "--policy", pol),
		e.run("status", "--state-dir", sd, "--policy", pol),
		e.run("status", "--json", "--state-dir", sd, "--policy", pol),
	}
	for i, r := range outs {
		if r.code != 0 {
			t.Fatalf("run %d: %d %s", i, r.code, r.stderr)
		}
		if strings.Contains(r.stdout+r.stderr, secret) {
			t.Fatalf("run %d leaked the planted secret:\n%s", i, r.stdout)
		}
	}
	filepath.WalkDir(filepath.Join(sd, "samples"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := os.ReadFile(p)
			if bytes.Contains(b, []byte(secret)) {
				t.Errorf("history %s contains the planted secret", p)
			}
		}
		return nil
	})
}

// T026 / H25 — even with every metric critical, watch starts no process other
// than its trusted read-only helpers.
func TestNoDesktopNotification(t *testing.T) {
	if !darwin() {
		t.Skip("darwin process listing")
	}
	e := newEnv(t)
	sd := stateDir(t)
	pol := e.writePolicy("version = 1\n[monitor.thresholds]\nload_per_cpu_warning = 0.1\nload_per_cpu_critical = 0.11\n" +
		"memory_available_warning = 1.0\nmemory_available_critical = 0.99\nfs_free_warning = 1.0\nfs_free_critical = 0.99\n" +
		"open_files_warning = 0.0001\nopen_files_critical = 0.0002\nwired_share_warning = 0.0001\n")
	cmd := exec.Command(binary, "watch", "--count", "2", "--interval", "10s", "--state-dir", sd, "--policy", pol)
	cmd.Env = e.vars()
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	deadline := time.Now().Add(13 * time.Second)
	for time.Now().Before(deadline) {
		o, _ := exec.Command("/usr/bin/pgrep", "-lP", itoa(cmd.Process.Pid)).Output()
		for _, ln := range strings.Split(strings.TrimSpace(string(o)), "\n") {
			if f := strings.Fields(ln); len(f) == 2 {
				seen[f[1]] = true
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	// Only the trusted read-only helpers (internal/proc trustedHelpers):
	// host statistics, the kernel-zone counter, and the agent view's process
	// table, service map and open-file reads.
	allowed := map[string]bool{"iostat": true, "vm_stat": true, "zprint": true, "ps": true, "launchctl": true, "lsof": true}
	for name := range seen {
		if !allowed[name] {
			t.Errorf("watch started %q", name)
		}
	}
	if !strings.Contains(strings.ToLower(out.String()), "critical") {
		t.Fatalf("thresholds did not force critical:\n%s", out.String())
	}
}
