// Package doctor reports what agent-reaper can and cannot observe on this host.
// Every probe is read-only; nothing is created or modified.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/markdl-dev/agent-reaper/internal/dashboard"
	"github.com/markdl-dev/agent-reaper/internal/execute"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/paths"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/proc"
	"github.com/markdl-dev/agent-reaper/internal/redact"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// Status values.
const (
	Available   = "available"
	Partial     = "partial"
	Unavailable = "unavailable"
)

// Capability is one observation capability (data-model.md Capability).
type Capability struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

// Probes are the injectable read-only operations doctor uses.
type Probes struct {
	GOOS       string
	Paths      paths.Env
	PolicyPath string
	Explicit   bool
	// PolicyPathErr is set when the default policy location cannot be resolved.
	PolicyPathErr error
	Collect       func(ctx context.Context, opt proc.Options) (*proc.Snapshot, error)
	Stat          func(string) (fs.FileInfo, error)
	LookPath      func(string) (string, error)
	// OpenReadOnly opens and immediately closes a path without reading it,
	// within a time limit (ErrProbeTimeout when it does not finish).
	OpenReadOnly func(ctx context.Context, path string) error
	// StateDir, when set (--state-dir), replaces the default state location.
	StateDir string
	// NewWatcher opens the apply watcher (probed on doctor's own pid).
	NewWatcher func() (execute.Watcher, error)
	// MonitorSample takes one read-only host monitoring sample (F03).
	MonitorSample func(ctx context.Context) monitor.Sample
	// HistoryWindow is the pressure derivation window under the effective policy.
	HistoryWindow time.Duration
	// Growth are the configured growth targets; they are checked, never
	// walked.
	Growth []monitor.GrowthTarget
	// ProbeAddress and ProbeTimeout describe the configured loopback probe
	// ("" when none). Doctor never contacts it.
	ProbeAddress string
	ProbeTimeout time.Duration
}

// System returns real probes.
func System(goos, policyPath string, explicit bool) Probes {
	return Probes{
		GOOS: goos, Paths: paths.System(), PolicyPath: policyPath, Explicit: explicit,
		Collect: func(ctx context.Context, opt proc.Options) (*proc.Snapshot, error) {
			return proc.NewCollector().Collect(ctx, opt)
		},
		Stat:       os.Stat,
		LookPath:   exec.LookPath,
		NewWatcher: execute.NewWatcher,
		MonitorSample: func(ctx context.Context) monitor.Sample {
			home, _ := os.UserHomeDir()
			c := &monitor.HostCollector{Src: monitor.DefaultSources(), Budget: 10 * time.Second, Filesystems: []monitor.FSTarget{{Key: "~", Path: home}}}
			return c.Collect(ctx)
		},
		OpenReadOnly: func(ctx context.Context, p string) error {
			_, err := openBounded(ctx, p, privacyProbeTimeout)
			return err
		},
	}
}

// Helpers whose availability is reported.
var Helpers = []string{"ps", "launchctl", "lsof", "git", "docker", "tmux"}

// Run executes all probes.
func Run(ctx context.Context, pr Probes) []Capability {
	var out []Capability
	add := func(name, status, reason string) { out = append(out, Capability{name, status, reason}) }

	home, _ := pr.Paths.Home()
	snap, err := pr.Collect(ctx, proc.Options{SampleWindow: 200 * time.Millisecond, Home: home})
	if err != nil {
		add("process-table", Unavailable, err.Error())
		for _, n := range []string{"own-process-details", "other-user-details", "activity-sampling", "service-manager"} {
			add(n, Unavailable, "process collection failed: "+err.Error())
		}
	} else {
		add("process-table", Available, fmt.Sprintf("%d processes visible", len(snap.Processes)))
		self := snap.Processes[snap.SelfPID]
		switch {
		case self == nil:
			add("own-process-details", Unavailable, "own process not found in snapshot")
		case self.DetailsReadable:
			add("own-process-details", Available, "arguments and environment variable names readable for your processes")
		default:
			add("own-process-details", Unavailable, self.ReadError)
		}
		other := 0
		for _, p := range snap.Processes {
			if p.UID != snap.CurrentUID {
				other++
			}
		}
		if other > 0 {
			add("other-user-details", Partial, fmt.Sprintf("%d processes of other users are visible in the process table only; they are always classified protected", other))
		} else {
			add("other-user-details", Available, "no processes of other users visible")
		}
		if snap.SamplingAvailable {
			add("activity-sampling", Available, "CPU activity sampled over "+snap.SamplingWindow.String())
		} else {
			add("activity-sampling", Unavailable, snap.SamplingError+"; detached processes will be unknown")
		}
		if snap.ServiceMapAvailable {
			add("service-manager", Available, "service-manager job list readable")
		} else {
			add("service-manager", Unavailable, snap.ServiceMapError+"; detached processes will be unknown")
		}
	}

	if pr.GOOS == "darwin" && home == "" {
		add("privacy-protected-folders", Unavailable, "cannot determine the home directory; privacy permission not probed")
	} else if pr.GOOS == "darwin" {
		// Opening (not listing) this directory requires Full Disk Access. The
		// open can block, so it runs bounded; a timeout leaves access unknown.
		db := filepath.Join(home, "Library", "Application Support", "com.apple.TCC")
		switch err := pr.OpenReadOnly(ctx, db); {
		case errors.Is(err, ErrProbeTimeout):
			add("privacy-protected-folders", Unavailable, "Full Disk Access unknown: the read-only check "+err.Error())
		case err == nil:
			add("privacy-protected-folders", Available, "Full Disk Access granted to this process")
		case errors.Is(err, fs.ErrPermission):
			add("privacy-protected-folders", Unavailable, "no Full Disk Access; privacy-protected folders are unreadable (scheduled jobs inherit this)")
		default:
			add("privacy-protected-folders", Partial, "could not determine: "+err.Error())
		}
	} else {
		add("privacy-protected-folders", Available, "no privacy-permission layer on "+pr.GOOS)
	}

	policyProblem := "" // why serve would stop at start because of its policy
	switch p, err := policy.Load(pr.PolicyPath, pr.Explicit); {
	case pr.PolicyPathErr != nil:
		policyProblem = "cannot determine the default policy location: " + pr.PolicyPathErr.Error()
		add("policy-file", Unavailable, policyProblem)
	case err != nil:
		policyProblem = err.Error()
		add("policy-file", Unavailable, err.Error())
	case p.Source == "defaults":
		add("policy-file", Available, "not present at "+pr.PolicyPath+"; built-in defaults in use")
	default:
		add("policy-file", Available, fmt.Sprintf("%s valid: %d protect rule(s), %d override(s)", p.Source, len(p.Protect), len(p.Overrides)))
		for _, o := range p.Overrides {
			add("policy-override:"+o.Name, Partial, fmt.Sprintf("built-in protection %q disabled: %s", o.UnprotectClass, o.Reason))
		}
	}

	if d, err := pr.Paths.ConfigDir(); err != nil {
		add("config-dir", Unavailable, err.Error())
	} else {
		dirCapability(pr, add, "config-dir", d)
	}
	stateDir, stateErr := pr.Paths.StateDir()
	if pr.StateDir != "" {
		stateDir, stateErr = pr.StateDir, nil
	}
	if d, err := stateDir, stateErr; err != nil {
		add("state-dir", Unavailable, err.Error())
		add("dashboard", Unavailable, "state directory unknown: "+err.Error())
		monitorCapabilities(ctx, pr, add, "")
	} else {
		dashboardCapability(add, d, pr.StateDir != "", policyProblem)
		if _, err := os.Lstat(d); pr.StateDir != "" && errors.Is(err, fs.ErrNotExist) {
			// An explicit --state-dir is never created; plan refuses it.
			add("state-dir", Unavailable, d+" does not exist (explicit --state-dir is never created)")
		} else {
			dirCapability(pr, add, "state-dir", d)
		}
		cleanupCapabilities(add, d, pr.StateDir != "")
		monitorCapabilities(ctx, pr, add, d)
	}
	if pr.NewWatcher != nil {
		applyCapabilities(add, pr.NewWatcher)
	}

	for _, h := range Helpers {
		if h == "launchctl" && pr.GOOS != "darwin" {
			continue
		}
		if tp, ok := proc.TrustedHelper(h); ok && pr.GOOS == "darwin" {
			if _, err := pr.Stat(tp); err == nil {
				add("helper:"+h, Available, tp+" (fixed path used by the collector)")
			} else {
				add("helper:"+h, Unavailable, tp+" missing: the collector never falls back to PATH")
			}
			continue
		}
		if p, err := pr.LookPath(h); err == nil {
			add("helper:"+h, Available, p)
		} else {
			add("helper:"+h, Unavailable, "not found on PATH")
		}
	}

	switch pr.GOOS {
	case "darwin":
		add("platform", Available, "macOS: full support")
	case "linux":
		add("platform", Partial, "linux: process inventory only; service-manager membership unavailable, so detached processes are unknown")
	default:
		add("platform", Unavailable, pr.GOOS+" is not supported")
	}
	r := redact.New(home)
	for i := range out {
		out[i].Name = r.String(out[i].Name)
		out[i].Reason = r.String(out[i].Reason)
	}
	return out
}

func dirCapability(pr Probes, add func(string, string, string), name, dir string) {
	fi, err := pr.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		add(name, Available, dir+" (not created; nothing has been written)")
	case err != nil:
		add(name, Unavailable, dir+": "+err.Error())
	case !fi.IsDir():
		add(name, Unavailable, dir+" exists but is not a directory")
	case !ownedByUser(fi):
		add(name, Unavailable, dir+" is owned by another user")
	case fi.Mode().Perm()&0o700 != 0o700:
		add(name, Unavailable, fmt.Sprintf("%s permissions %#o lack owner read/write/execute; expected 0700", dir, fi.Mode().Perm()))
	case fi.Mode().Perm()&0o077 != 0:
		add(name, Partial, fmt.Sprintf("%s permissions %#o are too open; expected 0700", dir, fi.Mode().Perm()))
	default:
		add(name, Available, dir)
	}
}

// dashboardCapability reports whether `serve` could start with these
// settings (spec 004 FR-061): the policy loads, the state directory is
// private (or the default
// location can be created), the token file location is safe, and the default
// listen address is allowed. It starts nothing and writes nothing.
func dashboardCapability(add func(string, string, string), d string, explicit bool, policyProblem string) {
	if policyProblem != "" {
		add("dashboard", Unavailable, "serve would stop at start: policy: "+policyProblem)
		return
	}
	if _, err := dashboard.ParseListen(dashboard.DefaultListen, nil); err != nil {
		add("dashboard", Unavailable, "default listen address refused: "+err.Error())
		return
	}
	listen := "default listen " + dashboard.DefaultListen + " allowed; serve not started"
	if !filepath.IsAbs(d) {
		add("dashboard", Unavailable, d+" is not an absolute path (serve refuses it)")
		return
	}
	_, err := os.Lstat(d)
	switch {
	case errors.Is(err, fs.ErrNotExist) && explicit:
		add("dashboard", Unavailable, d+" does not exist (serve never creates an explicit --state-dir)")
	case errors.Is(err, fs.ErrNotExist):
		if anc, err := creatableFrom(d); err != nil {
			add("dashboard", Unavailable, d+" cannot be created: "+anc+": "+err.Error())
		} else {
			add("dashboard", Available, "the state directory is created privately at the first serve; "+listen)
		}
	case err != nil:
		add("dashboard", Unavailable, d+": "+err.Error())
	default:
		if err := state.CheckPrivateDirPath(d); err != nil {
			add("dashboard", Unavailable, err.Error())
		} else if err := dashboard.CheckTokenEntries(d); err != nil {
			add("dashboard", Unavailable, err.Error())
		} else if err := checkExistingLock(d); err != nil {
			add("dashboard", Unavailable, "state lock: "+err.Error())
		} else if err := writable(d); err != nil {
			add("dashboard", Unavailable, err.Error())
		} else {
			add("dashboard", Available, "the token file can be written privately in "+d+"; "+listen)
		}
	}
}

// accessCheck is access(2); a seam for read-only file systems in tests.
var accessCheck = unix.Access

// creatableFrom finds the nearest existing ancestor of d and checks,
// read-only (access(2)), that this user can create entries in it; a
// read-only file system or missing permission fails. It returns that ancestor.
func creatableFrom(d string) (string, error) {
	p := d
	for {
		fi, err := os.Stat(p)
		if err == nil {
			if !fi.IsDir() {
				return p, errors.New("not a directory")
			}
			// Creating the directory also flushes this parent, which opens it
			// for reading: read access is needed too.
			return p, accessCheck(p, unix.R_OK|unix.W_OK|unix.X_OK)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return p, err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return p, err
		}
		p = parent
	}
}

// writable checks, read-only (access(2)), that the existing state directory
// can take new entries and an existing lock can be opened read-write
// (read-only file system, ACL).
func writable(d string) error {
	if err := accessCheck(d, unix.R_OK|unix.W_OK|unix.X_OK); err != nil {
		return fmt.Errorf("cannot write in %s: %v", d, err)
	}
	p := filepath.Join(d, "lock")
	if _, err := os.Lstat(p); err == nil {
		if err := accessCheck(p, unix.R_OK|unix.W_OK); err != nil {
			return fmt.Errorf("cannot open %s for writing: %v", p, err)
		}
	}
	return nil
}

// checkExistingLock applies the state lock's own rules (private regular file,
// not a link) to an existing <state>/lock, read-only; an absent lock is fine.
func checkExistingLock(d string) error {
	p := filepath.Join(d, "lock")
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return state.CheckPrivateFile(p)
}

// Write renders capabilities as a table and returns the first write error.
func Write(w io.Writer, caps []Capability) error {
	for _, c := range caps {
		if _, err := fmt.Fprintf(w, "%-12s %-28s %s\n", c.Status, c.Name, c.Reason); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintln(w, "\nread-only: nothing was created or changed.")
	return err
}

// ownedByUser reports whether fi belongs to the invoking user; when ownership
// is not available (non-Unix FileInfo) the check is skipped.
func ownedByUser(fi fs.FileInfo) bool {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		return int(st.Uid) == os.Getuid()
	}
	return true
}
