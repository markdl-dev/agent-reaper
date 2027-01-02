package cli

import (
	"fmt"
	"io"

	"github.com/markdl-dev/agent-reaper/internal/capacity"
)

func runCapacity(in io.Reader, out, diag io.Writer) int {
	data, err := io.ReadAll(io.LimitReader(in, capacity.MaxBytes+1))
	if err != nil {
		fmt.Fprintln(diag, "capacity-sim: cannot read scenario")
		return ExitRuntime
	}
	report, err := capacity.Replay(string(data))
	if err != nil {
		fmt.Fprintln(diag, "capacity-sim:", err)
		return ExitUsage
	}
	if _, err := io.WriteString(out, report); err != nil {
		return ExitRuntime
	}
	return ExitOK
}
