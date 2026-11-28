package doctor

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

// cleanupCapabilities reports what plan/apply need from the state directory
// (spec FR-044): privacy, durable storage, ledger integrity, file system and
// lock. Every probe is read-only; nothing is created. Run redacts the text.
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
	lg, err := audit.New(sd).Read()
	switch {
	case err != nil:
		add("audit-ledger", Unavailable, err.Error()+"; plan and apply refuse")
	case len(lg.Problems) > 0:
		add("audit-ledger", Unavailable, fmt.Sprintf("damaged (line %d: %s); plan and apply refuse — see `agent-reaper audit`", lg.Problems[0].Line, lg.Problems[0].Msg))
	case lg.PartialTail && held:
		add("audit-ledger", Partial, fmt.Sprintf("%d record(s); last record being written", len(lg.Records)))
	case lg.PartialTail:
		add("audit-ledger", Unavailable, "incomplete last record (truncated write); plan and apply refuse")
	default:
		add("audit-ledger", Available, fmt.Sprintf("%d record(s), hash chain intact", len(lg.Records)))
	}
}
