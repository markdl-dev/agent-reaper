// Command agent-reaper observes AI agent processes on a host and explains,
// with evidence, which of them are protected, in use, or orphan candidates.
// Every command in this build is read-only.
package main

import (
	"os"

	"github.com/markdl-dev/agent-reaper/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:], os.Stdout, os.Stderr))
}
