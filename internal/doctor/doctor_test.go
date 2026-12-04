package doctor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

type fakeInfo struct {
	fs.FileInfo
	mode  fs.FileMode
	owner *syscall.Stat_t
}

func (f fakeInfo) Sys() any {
	if f.owner == nil {
		return nil
	}
	return f.owner
}

func (f fakeInfo) IsDir() bool       { return true }
func (f fakeInfo) Mode() fs.FileMode { return f.mode | fs.ModeDir }

func probes(t *testing.T, goos string) Probes {
	home := t.TempDir()
	self := proc.FakeProcess(10, 1, 501, "/usr/local/bin/agent-reaper", nil)
	other := proc.FakeProcess(11, 1, 0, "launchd", nil)
	other.DetailsReadable = false
	snap := proc.NewFakeSnapshot(10, 501, time.Now(), self, other)
	return Probes{
		GOOS:       goos,
		Paths:      paths.Env{GOOS: goos, Getenv: func(k string) string { return map[string]string{"HOME": home}[k] }},
		PolicyPath: filepath.Join(home, "absent.toml"),
		Collect:    func(context.Context, proc.Options) (*proc.Snapshot, error) { return snap, nil },
		Stat: func(p string) (fs.FileInfo, error) {
			if p == "/bin/ps" || p == "/bin/launchctl" {
				return fakeInfo{mode: 0o755}, nil
			}
			return nil, fs.ErrNotExist
		},
		LookPath: func(n string) (string, error) {
			if n == "docker" {
				return "", errors.New("missing")
			}
			return "/usr/bin/" + n, nil
		},
		OpenReadOnly: func(context.Context, string) error { return fs.ErrPermission },
	}
}

func byName(caps []Capability) map[string]Capability {
	m := map[string]Capability{}
	for _, c := range caps {
		m[c.Name] = c
	}
	return m
}

func TestDoctorDarwin(t *testing.T) {
	m := byName(Run(context.Background(), probes(t, "darwin")))
	expect := map[string]string{
		"process-table": Available, "own-process-details": Available, "other-user-details": Partial,
		"activity-sampling": Available, "service-manager": Available, "privacy-protected-folders": Unavailable,
		"policy-file": Available, "config-dir": Available, "state-dir": Available, "helper:docker": Unavailable,
		"helper:launchctl": Available, "platform": Available,
	}
	for name, status := range expect {
		if m[name].Status != status {
			t.Errorf("%s: %+v want %s", name, m[name], status)
		}
	}
}

func TestDoctorFailuresAndPermissions(t *testing.T) {
	pr := probes(t, "linux")
	pr.Collect = func(context.Context, proc.Options) (*proc.Snapshot, error) { return nil, errors.New("no /proc") }
	pr.Stat = func(string) (fs.FileInfo, error) { return fakeInfo{mode: 0o755}, nil }
	m := byName(Run(context.Background(), pr))
	for _, n := range []string{"process-table", "own-process-details", "other-user-details", "activity-sampling", "service-manager"} {
		if c, ok := m[n]; !ok || c.Status != Unavailable {
			t.Errorf("%s must be reported unavailable after collection failure: %+v", n, c)
		}
	}
	if m["state-dir"].Status != Partial || m["platform"].Status != Partial {
		t.Errorf("unexpected: %+v", m)
	}
	if _, ok := m["helper:launchctl"]; ok {
		t.Error("launchctl must not be probed on linux")
	}
	bad := filepath.Join(t.TempDir(), "p.toml")
	if err := os.WriteFile(bad, []byte("nope = ="), 0o600); err != nil {
		t.Fatal(err)
	}
	pr.PolicyPath = bad
	if m := byName(Run(context.Background(), pr)); m["policy-file"].Status != Unavailable {
		t.Errorf("invalid policy: %+v", m["policy-file"])
	}
}

func TestDoctorShortensHomePaths(t *testing.T) {
	pr := probes(t, "darwin")
	home, _ := pr.Paths.Home()
	for _, c := range Run(context.Background(), pr) {
		if strings.Contains(c.Reason, home) {
			t.Errorf("%s reason leaks home path: %s", c.Name, c.Reason)
		}
	}
}

// Pass 6: doctor probes the fixed helper paths and names active overrides.
func TestDoctorTrustedHelpersAndOverrides(t *testing.T) {
	pr := probes(t, "darwin")
	statted := map[string]bool{}
	pr.Stat = func(p string) (fs.FileInfo, error) { statted[p] = true; return nil, fs.ErrNotExist }
	pr.LookPath = func(n string) (string, error) { return "/shadow/" + n, nil }
	pol := filepath.Join(t.TempDir(), "p.toml")
	if err := os.WriteFile(pol, []byte("version = 1\n[[override]]\nname = \"lab\"\nunprotect_class = \"gateway\"\nreason = \"testing\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pr.PolicyPath = pol
	m := byName(Run(context.Background(), pr))
	if tp, ok := proc.TrustedHelper("ps"); ok {
		if !statted[tp] || strings.Contains(m["helper:ps"].Reason, "/shadow/") {
			t.Errorf("ps probed via PATH: %+v", m["helper:ps"])
		}
	}
	o, ok := m["policy-override:lab"]
	if !ok || !strings.Contains(o.Reason, "gateway") || !strings.Contains(o.Reason, "testing") {
		t.Errorf("override not named: %+v", o)
	}
}

// Pass 10: override names are redacted in capability identifiers.
func TestDoctorOverrideNameRedacted(t *testing.T) {
	pr := probes(t, "darwin")
	pol := filepath.Join(t.TempDir(), "p.toml")
	if err := os.WriteFile(pol, []byte("version = 1\n[[override]]\nname = \"ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123\"\nunprotect_class = \"gateway\"\nreason = \"r\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pr.PolicyPath = pol
	for _, c := range Run(context.Background(), pr) {
		if strings.Contains(c.Name, "ghp_ABCDEFGHIJKLMNOPQRSTUVWXYZ0123") {
			t.Errorf("override name leaked: %s", c.Name)
		}
	}
}

// Pass 26: no relative privacy probe when HOME is unavailable.
func TestDoctorPrivacyWithoutHome(t *testing.T) {
	pr := probes(t, "darwin")
	pr.Paths = paths.Env{GOOS: "darwin", Getenv: func(string) string { return "" }}
	probed := false
	pr.OpenReadOnly = func(context.Context, string) error { probed = true; return nil }
	m := byName(Run(context.Background(), pr))
	if probed || m["privacy-protected-folders"].Status != Unavailable {
		t.Errorf("probed=%v cap=%+v", probed, m["privacy-protected-folders"])
	}
}

// Pass 27: owner permissions are validated.
func TestDoctorOwnerPermissions(t *testing.T) {
	pr := probes(t, "darwin")
	pr.Stat = func(p string) (fs.FileInfo, error) {
		if p == "/bin/ps" || p == "/bin/launchctl" {
			return fakeInfo{mode: 0o755}, nil
		}
		return fakeInfo{mode: 0o600}, nil
	}
	if m := byName(Run(context.Background(), pr)); m["state-dir"].Status != Unavailable {
		t.Errorf("0600 dir: %+v", m["state-dir"])
	}
}

// Pass 28: a directory owned by another user is reported unavailable.
func TestDoctorForeignOwnedDir(t *testing.T) {
	pr := probes(t, "darwin")
	pr.Stat = func(p string) (fs.FileInfo, error) {
		if p == "/bin/ps" || p == "/bin/launchctl" {
			return fakeInfo{mode: 0o755}, nil
		}
		return fakeInfo{mode: 0o700, owner: &syscall.Stat_t{Uid: uint32(os.Getuid() + 1)}}, nil
	}
	if m := byName(Run(context.Background(), pr)); m["state-dir"].Status != Unavailable || !strings.Contains(m["state-dir"].Reason, "another user") {
		t.Errorf("foreign-owned dir: %+v", m["state-dir"])
	}
}
