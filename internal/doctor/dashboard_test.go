package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listing returns the names under dir (to prove doctor writes nothing).
func listing(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// Spec 004 T043 / FR-061: the dashboard row says whether `serve` could start
// with the current settings, without starting anything or writing.
func TestDoctorDashboardRow(t *testing.T) {
	row := func(pr Probes) Capability {
		t.Helper()
		for _, c := range Run(context.Background(), pr) {
			if c.Name == "dashboard" {
				return c
			}
		}
		t.Fatal("no dashboard row")
		return Capability{}
	}
	private := func() string {
		d := filepath.Join(t.TempDir(), "state")
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// A private state directory: available, default listen allowed.
	d := private()
	pr := probes(t, "darwin")
	pr.StateDir = d
	if c := row(pr); c.Status != Available || !strings.Contains(c.Reason, "127.0.0.1:7341") {
		t.Errorf("private dir: %+v", c)
	}
	if got := listing(t, d); len(got) != 0 {
		t.Errorf("doctor wrote %v", got)
	}

	// The default location not created yet: available (serve creates it).
	pr = probes(t, "darwin")
	if c := row(pr); c.Status != Available {
		t.Errorf("default location absent: %+v", c)
	}

	// An explicit --state-dir that does not exist: unavailable.
	pr = probes(t, "darwin")
	pr.StateDir = filepath.Join(t.TempDir(), "missing")
	if c := row(pr); c.Status != Unavailable {
		t.Errorf("missing explicit dir: %+v", c)
	}

	// Not private, or a symbolic link: unavailable with the reason.
	open := private()
	if err := os.Chmod(open, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(private(), link); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{"0755": open, "symlink": link} {
		pr = probes(t, "darwin")
		pr.StateDir = dir
		if c := row(pr); c.Status != Unavailable || c.Reason == "" {
			t.Errorf("%s: %+v", name, c)
		}
	}

	// A planted symlink or hard link at the token file: unavailable.
	for _, name := range []string{"dashboard-token", "dashboard-token.tmp"} {
		d := private()
		if err := os.Symlink(filepath.Join(t.TempDir(), "victim"), filepath.Join(d, name)); err != nil {
			t.Fatal(err)
		}
		pr = probes(t, "darwin")
		pr.StateDir = d
		if c := row(pr); c.Status != Unavailable || !strings.Contains(c.Reason, "symbolic link") {
			t.Errorf("%s symlink: %+v", name, c)
		}
	}

	// An existing lock file that serve's lock call would refuse: unavailable.
	for name, mk := range map[string]func(string) error{
		"symlink": func(p string) error { return os.Symlink(filepath.Join(t.TempDir(), "x"), p) },
		"0644":    func(p string) error { return os.WriteFile(p, nil, 0o644) },
		"dir":     func(p string) error { return os.Mkdir(p, 0o700) },
	} {
		d := private()
		if err := mk(filepath.Join(d, "lock")); err != nil {
			t.Fatal(err)
		}
		if name == "0644" {
			_ = os.Chmod(filepath.Join(d, "lock"), 0o644)
		}
		pr = probes(t, "darwin")
		pr.StateDir = d
		if c := row(pr); c.Status != Unavailable {
			t.Errorf("lock %s: %+v", name, c)
		}
	}
	// A private lock file (left by any earlier command) is fine.
	d = private()
	if err := os.WriteFile(filepath.Join(d, "lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	pr = probes(t, "darwin")
	pr.StateDir = d
	if c := row(pr); c.Status != Available {
		t.Errorf("private lock: %+v", c)
	}

	// The default location absent and its nearest existing ancestor not
	// writable: serve could not create it, so unavailable.
	pr = probes(t, "darwin")
	home := pr.Paths.Getenv("HOME")
	if err := os.Chmod(home, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(home, 0o700)
	if c := row(pr); c.Status != Unavailable || !strings.Contains(c.Reason, "cannot be created") {
		t.Errorf("unwritable parent: %+v", c)
	}

	// Existing storage that cannot be written (read-only file system, ACL):
	// unavailable. Simulated through the access seam.
	d = private()
	oldAccess := accessCheck
	accessCheck = func(p string, mode uint32) error {
		if p == d {
			return errors.New("read-only file system")
		}
		return nil
	}
	pr = probes(t, "darwin")
	pr.StateDir = d
	c := row(pr)
	accessCheck = oldAccess
	if c.Status != Unavailable || !strings.Contains(c.Reason, "read-only") {
		t.Errorf("unwritable existing dir: %+v", c)
	}

	// A relative state directory is refused, as state.Open refuses it.
	pr = probes(t, "darwin")
	pr.StateDir = "relative/state"
	if c := row(pr); c.Status != Unavailable || !strings.Contains(c.Reason, "absolute") {
		t.Errorf("relative state dir: %+v", c)
	}

	// An invalid policy: serve stops at start, so the row is unavailable
	// (review B pass 8).
	d = private()
	bad := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(bad, []byte("version = 99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pr = probes(t, "darwin")
	pr.StateDir, pr.PolicyPath, pr.Explicit = d, bad, true
	if c := row(pr); c.Status != Unavailable || !strings.Contains(c.Reason, "policy") {
		t.Errorf("invalid policy: %+v", c)
	}

	// An ancestor that can be written but not read (0300): creating the
	// directory flushes the parent, which needs read access (review B pass 10).
	pr = probes(t, "darwin")
	home3 := pr.Paths.Getenv("HOME")
	if err := os.Chmod(home3, 0o300); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(home3, 0o700)
	if c := row(pr); c.Status != Unavailable {
		t.Errorf("write-only parent: %+v", c)
	}
}
