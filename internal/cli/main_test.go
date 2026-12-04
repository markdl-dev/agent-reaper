package cli

import (
	"os"
	"testing"

	"github.com/markdl-dev/agent-reaper/internal/doctor"
)

// TestMain serves doctor's privacy-check child (doctor re-executes the
// running binary, here the test binary) and gives the package a private
// HOME, so no test reads the real home directory. Tests that need another
// HOME still set it themselves.
func TestMain(m *testing.M) {
	if code, ok := doctor.ChildMain(); ok {
		os.Exit(code)
	}
	home, err := os.MkdirTemp("", "agent-reaper-cli-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
