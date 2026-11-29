package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/execute"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// cleanupCapabilities reports what plan/apply need from the state directory
// (spec FR-044): privacy, durable storage, ledger integrity, file system and
// lock. Every probe is read-only; nothing is created. Run redacts the text.
// applyCapabilities reports whether apply can run here (spec FR-042, FR-045,
// FR-047): exit and program-replacement watching, probed on doctor's own pid.
func applyCapabilities(add func(string, string, string), newWatcher func() (execute.Watcher, error)) {
	w, err := newWatcher()
	if err != nil {
		add("apply", Unavailable, err.Error()+"; apply refuses (plan, plan list, plan show and audit still work)")
		return
	}
	defer w.Close()
	if err := w.Add(os.Getpid()); err != nil {
		add("apply", Unavailable, "exit/exec watching probe failed: "+err.Error()+"; apply refuses")
		return
	}
	add("apply", Available, "exit/exec/fork watching available; signals go to the invoking user's own processes one at a time, never to groups: "+
		"graceful stop requests (SIGTERM) for cleanup plans, forced termination (SIGKILL) only for separately authorized escalation plans")
	add("identity-check", Partial, "pid, start time, owner, executable and command name are re-checked after watching starts and just before each signal; "+
		"a small residual window remains between the last check and the signal (no exact process handle without private APIs) — see docs/safety/process-identity.md")
}

func cleanupCapabilities(add func(string, string, string), dir string, explicit bool) {
	add("durable-storage", Available, state.DurableMethod()+" flush before every plan file and audit record")
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		if explicit {
			add("cleanup-state", Unavailable, dir+" does not exist; an explicit --state-dir is never created, so plan refuses")
			return
		}
		add("cleanup-state", Available, "not created yet; `plan` creates it with mode 0700")
		add("audit-ledger", Available, "no ledger yet (nothing has been planned)")
		return
	}
	sd, err := state.Open(dir, false)
	if err != nil {
		add("cleanup-state", Unavailable, err.Error()+"; plan and apply refuse until fixed")
		return
	}
	add("cleanup-state", Available, dir+" is private to the invoking user")
	if fsType, network := fileSystemType(dir); network {
		add("state-filesystem", Partial, fsType+": file locking and durable flushes on network volumes are unverified")
	} else if fsType != "" {
		add("state-filesystem", Available, fsType)
	}
	held, err := sd.LockHeld()
	switch {
	case err != nil:
		add("state-lock", Unavailable, err.Error())
	case held:
		add("state-lock", Partial, "held by a running plan or apply")
	default:
		add("state-lock", Available, "free")
	}
	probeHeld := func() bool { h, _ := sd.LockHeld(); return h }
	lg, problems, inProgress, err := audit.View(audit.New(sd).Read, probeHeld, 100*time.Millisecond)
	switch {
	case err != nil:
		add("audit-ledger", Unavailable, err.Error()+"; plan and apply refuse")
	case len(problems) > 0:
		add("audit-ledger", Unavailable, fmt.Sprintf("damaged (line %d: %s); plan and apply refuse — see `agent-reaper audit`", problems[0].Line, problems[0].Msg))
	case inProgress:
		add("audit-ledger", Partial, fmt.Sprintf("%d record(s); a write is in progress", len(lg.Records)))
	default:
		add("audit-ledger", Available, fmt.Sprintf("%d record(s), hash chain intact", len(lg.Records)))
	}
}
