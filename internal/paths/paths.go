// Package paths resolves agent-reaper's configuration and state locations.
// It never creates directories.
package paths

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
)

// Env abstracts environment and platform lookups for tests.
type Env struct {
	Getenv func(string) string
	GOOS   string
}

// System returns the real environment.
func System() Env { return Env{Getenv: os.Getenv, GOOS: runtime.GOOS} }

// Home returns the user's home directory.
func (e Env) Home() (string, error) {
	h := e.Getenv("HOME")
	switch {
	case h == "":
		return "", errors.New("HOME is not set")
	case !filepath.IsAbs(h):
		return "", errors.New("HOME is not an absolute path")
	}
	return h, nil
}

// ConfigDir is $XDG_CONFIG_HOME/agent-reaper or ~/.config/agent-reaper.
func (e Env) ConfigDir() (string, error) {
	if x := e.Getenv("XDG_CONFIG_HOME"); x != "" && filepath.IsAbs(x) {
		return filepath.Join(x, "agent-reaper"), nil
	}
	h, err := e.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, ".config", "agent-reaper"), nil
}

// PolicyFile is the default policy path.
func (e Env) PolicyFile() (string, error) {
	d, err := e.ConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "policy.toml"), nil
}

// StateDir is ~/Library/Application Support/agent-reaper on macOS and
// $XDG_STATE_HOME/agent-reaper or ~/.local/state/agent-reaper elsewhere.
func (e Env) StateDir() (string, error) {
	if e.GOOS != "darwin" {
		if x := e.Getenv("XDG_STATE_HOME"); x != "" && filepath.IsAbs(x) {
			return filepath.Join(x, "agent-reaper"), nil
		}
	}
	h, err := e.Home()
	if err != nil {
		return "", err
	}
	if e.GOOS == "darwin" {
		return filepath.Join(h, "Library", "Application Support", "agent-reaper"), nil
	}
	return filepath.Join(h, ".local", "state", "agent-reaper"), nil
}
