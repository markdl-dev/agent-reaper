package timeline

import (
	"context"

	"github.com/markdl-dev/agent-reaper/internal/hygiene"
)

// File allocation observations still work without process evidence.
func identify(int) (Process, int, bool)                             { return Process{}, 0, false }
func writable(context.Context, int) (map[hygiene.FileID]bool, bool) { return nil, false }
