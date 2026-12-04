// Command agent-reaper observes AI agent processes on a host and explains,
// with evidence, which of them are protected, in use, or orphan candidates.
// Every command in this build is read-only.
package main

import (
	"os"

	"github.com/markdl-dev/agent-reaper/internal/cli"
	"github.com/markdl-dev/agent-reaper/internal/doctor"
)

func main() {
	// doctor's bounded privacy check re-executes this program as a child
	// that only opens and closes one path.
	if code, ok := doctor.ChildMain(); ok {
		os.Exit(code)
	}
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr))
}
