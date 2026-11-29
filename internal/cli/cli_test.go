package cli

import (
	"bytes"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/proc"
)

func withFake(t *testing.T, snap *proc.Snapshot, err error) {
	t.Helper()
	old := newCollector
	newCollector = func() proc.Collector { return proc.FakeCollector{Snap: snap, Err: err} }
	t.Cleanup(func() { newCollector = old })
}

func run(args ...string) (int, string, string) {
	var so, se bytes.Buffer
	code := Main(args, &so, &se)
	return code, so.String(), se.String()
}

func noPolicy(t *testing.T) string { return filepath.Join(t.TempDir(), "absent.toml") }

func TestExplainIdentityChangedAndGone(t *testing.T) {
	s := proc.NewFakeSnapshot(1, 501, time.Now())
	s.Changed[4242] = true
	withFake(t, s, nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if code, _, se := run("explain", "4242"); code != ExitNotFound || !strings.Contains(se, "changed identity") {
		t.Errorf("changed: %d %q", code, se)
	}
	if code, _, se := run("explain", "4243"); code != ExitNotFound || !strings.Contains(se, "not found (gone)") {
		t.Errorf("gone: %d %q", code, se)
	}
}

func TestExplainShowsUnknownReasons(t *testing.T) {
	p := proc.FakeProcess(77, 1, 501, "/opt/homebrew/bin/node", []string{"node", "/x/node_modules/@x/mcp-server/index.js"}, "CLAUDECODE")
	p.CPUPercent = nil
	s := proc.NewFakeSnapshot(1, 501, time.Now(), p)
	s.SamplingAvailable = false
	s.SamplingError = "ps failed"
	withFake(t, s, nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	code, so, _ := run("explain", strconv.Itoa(77))
	if code != ExitOK || !strings.Contains(so, "Verdict: UNKNOWN") || !strings.Contains(so, "Missing evidence:") || !strings.Contains(so, "ps failed") {
		t.Errorf("explain unknown: %d\n%s", code, so)
	}
}

func TestCollectorFailure(t *testing.T) {
	withFake(t, nil, errors.New("sysctl denied"))
	// explicit missing policy is a policy error (exit 4) before collection
	if code, _, _ := run("scan", "--policy", noPolicy(t)); code != ExitPolicy {
		t.Errorf("explicit missing policy: %d", code)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if code, _, se := run("scan"); code != ExitRuntime || !strings.Contains(se, "sysctl denied") {
		t.Errorf("collector failure: %d %q", code, se)
	}
}

func TestParse(t *testing.T) {
	o, err := parse([]string{"--json", "explain", "12", "--sample=2s", "--policy", "/x.toml"})
	if err != nil || o.cmd != "explain" || o.positional[0] != "12" || !o.json || *o.sample != 2*time.Second || o.policy != "/x.toml" || !o.policySet {
		t.Fatalf("parse: %+v %v", o, err)
	}
	for _, bad := range [][]string{{"--policy"}, {"--json=1"}, {"--sample", "x"}, {"--verdict", "maybe"}, {"--nope"}, {"--policy="}} {
		if _, err := parse(bad); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
	if code, so, _ := run("--help"); code != ExitOK || !strings.Contains(so, "Only apply signals processes") || !strings.Contains(so, "forced termination (SIGKILL) happens only when applying a separately created") {
		t.Errorf("help: %d", code)
	}
	if code, _, _ := run(); code != ExitUsage {
		t.Errorf("no args: %d", code)
	}
}

// Pass 8: flags a command does not support are usage errors.
func TestPerCommandFlags(t *testing.T) {
	withFake(t, proc.NewFakeSnapshot(1, 501, time.Now()), nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, args := range [][]string{{"explain", "1", "--all"}, {"explain", "1", "--verdict", "unknown"}, {"doctor", "--sample", "1s"}, {"doctor", "--all"}, {"version", "--json"}} {
		if code, _, se := run(args...); code != ExitUsage || !strings.Contains(se, "not supported") {
			t.Errorf("%v: code %d %q", args, code, se)
		}
	}
	if code, so, _ := run("scan", "--version"); code != ExitOK || !strings.Contains(so, "agent-reaper") {
		t.Errorf("global --version: %d", code)
	}
}

// Pass 9: version output names version, commit and build date.
func TestVersionMetadata(t *testing.T) {
	old := [3]string{Version, Commit, BuildDate}
	Version, Commit, BuildDate = "v1.2.3", "abc123", "2026-11-28T00:00:00Z"
	t.Cleanup(func() { Version, Commit, BuildDate = old[0], old[1], old[2] })
	code, so, _ := run("version")
	for _, want := range []string{"v1.2.3", "commit abc123", "built 2026-11-28T00:00:00Z"} {
		if code != ExitOK || !strings.Contains(so, want) {
			t.Errorf("version output %q missing %q", so, want)
		}
	}
}

// Pass 11: usage errors never echo secrets.
func TestUsageErrorsRedacted(t *testing.T) {
	for _, args := range [][]string{{"scan", "--api-key=hunter2hunter2"}, {"scan", "--token=ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123"}, {"explain", "sk-proj-ABCDEFGHIJKLMNOPQRSTUV123"}} {
		code, _, se := run(args...)
		if code != ExitUsage {
			t.Errorf("%v: code %d", args, code)
		}
		for _, s := range []string{"hunter2hunter2", "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123", "sk-proj-ABCDEFGHIJKLMNOPQRSTUV123"} {
			if strings.Contains(se, s) {
				t.Errorf("%v: secret echoed: %q", args, se)
			}
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// Pass 21: doctor text output write failures exit 1.
func TestDoctorWriteError(t *testing.T) {
	withFake(t, proc.NewFakeSnapshot(1, 501, time.Now()), nil)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var se bytes.Buffer
	if code := Main([]string{"doctor"}, failingWriter{}, &se); code != ExitRuntime {
		t.Errorf("code %d, stderr %q", code, se.String())
	}
}

// Pass 23: usage errors win over policy-path resolution failures.
func TestUsageBeforePolicyPath(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	for _, args := range [][]string{{"bogus"}, {"explain", "abc"}, {"scan", "extra"}, {"explain"}} {
		if code, _, _ := run(args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}

// Pass 24: doctor reports a degraded environment instead of exiting early;
// sub-resolution --sample is a usage error.
func TestDoctorWithoutHomeAndSampleResolution(t *testing.T) {
	withFake(t, proc.NewFakeSnapshot(1, 501, time.Now()), nil)
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	code, so, _ := run("doctor")
	if !strings.Contains(so, "policy-file") || !strings.Contains(so, "cannot determine the default policy location") {
		t.Errorf("doctor without HOME: code %d\n%s", code, so)
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if code, _, se := run("scan", "--sample", "1ns"); code != ExitUsage || !strings.Contains(se, "cannot resolve") {
		t.Errorf("--sample 1ns: %d %q", code, se)
	}
}
