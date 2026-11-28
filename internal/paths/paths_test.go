package paths

import "testing"

func env(goos string, kv map[string]string) Env {
	return Env{GOOS: goos, Getenv: func(k string) string { return kv[k] }}
}

func TestPaths(t *testing.T) {
	e := env("darwin", map[string]string{"HOME": "/Users/a"})
	if d, _ := e.ConfigDir(); d != "/Users/a/.config/agent-reaper" {
		t.Errorf("config %s", d)
	}
	if d, _ := e.StateDir(); d != "/Users/a/Library/Application Support/agent-reaper" {
		t.Errorf("state %s", d)
	}
	if p, _ := e.PolicyFile(); p != "/Users/a/.config/agent-reaper/policy.toml" {
		t.Errorf("policy %s", p)
	}
	l := env("linux", map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "/x/cfg", "XDG_STATE_HOME": "/x/st"})
	if d, _ := l.ConfigDir(); d != "/x/cfg/agent-reaper" {
		t.Errorf("xdg config %s", d)
	}
	if d, _ := l.StateDir(); d != "/x/st/agent-reaper" {
		t.Errorf("xdg state %s", d)
	}
	rel := env("linux", map[string]string{"HOME": "/home/a", "XDG_CONFIG_HOME": "relative"})
	if d, _ := rel.ConfigDir(); d != "/home/a/.config/agent-reaper" {
		t.Errorf("relative XDG must be ignored: %s", d)
	}
	if _, err := env("linux", nil).StateDir(); err == nil {
		t.Error("missing HOME must error")
	}
	if d, err := env("linux", map[string]string{"XDG_STATE_HOME": "/x/st"}).StateDir(); err != nil || d != "/x/st/agent-reaper" {
		t.Errorf("XDG_STATE_HOME without HOME: %q %v", d, err)
	}
}

// Pass 27: a relative HOME is rejected.
func TestRelativeHomeRejected(t *testing.T) {
	if _, err := env("darwin", map[string]string{"HOME": "."}).PolicyFile(); err == nil {
		t.Error("relative HOME accepted")
	}
}
