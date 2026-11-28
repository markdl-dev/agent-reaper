package policy

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDefaultsAndMissingFile(t *testing.T) {
	p, err := Load(filepath.Join(t.TempDir(), "missing.toml"), false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != "defaults" || p.GracePeriod != 10*time.Minute || p.SamplingWindow != time.Second || p.IdleCPUPercent != 1 {
		t.Fatalf("bad defaults: %+v", p)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.toml"), true); err == nil {
		t.Fatal("explicit missing policy must fail closed")
	}
}

func TestValidPolicy(t *testing.T) {
	src := `version = 1
[sampling]
window = "2s"
idle_cpu_percent = 2.5
[classify]
grace_period = "30s"
[[protect]]
name = "backup"
executable = "/usr/local/bin/backupd"
reason = "nightly backups"
[[protect]]
name = "codex-dev"
harness = "codex"
role = "dev-server"
reason = "keep codex dev servers"
[[override]]
name = "test-only"
unprotect_class = "multiplexer"
reason = "lab host"
`
	p, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if p.SamplingWindow != 2*time.Second || p.IdleCPUPercent != 2.5 || p.GracePeriod != 30*time.Second {
		t.Fatalf("values not applied: %+v", p)
	}
	if len(p.Protect) != 2 || len(p.Overrides) != 1 || p.ClassActive("multiplexer") || !p.ClassActive("gateway") {
		t.Fatalf("rules/overrides: %+v", p)
	}
}

func TestInvalidPolicies(t *testing.T) {
	cases := map[string]string{
		"no version":        `[sampling]` + "\n" + `window = "1s"`,
		"bad version":       `version = 2`,
		"syntax":            `version = = 1`,
		"unknown key":       "version = 1\nfoo = 1",
		"unknown nested":    "version = 1\n[sampling]\nwindoww = \"1s\"",
		"bad type":          "version = 1\n[sampling]\nwindow = 5",
		"window bound":      "version = 1\n[sampling]\nwindow = \"11s\"",
		"negative window":   "version = 1\n[sampling]\nwindow = \"-1s\"",
		"cpu bound":         "version = 1\n[sampling]\nidle_cpu_percent = 101.0",
		"grace low":         "version = 1\n[classify]\ngrace_period = \"1s\"",
		"grace high":        "version = 1\n[classify]\ngrace_period = \"25h\"",
		"rule no reason":    "version = 1\n[[protect]]\nname = \"x\"\nexecutable = \"x\"",
		"rule no matcher":   "version = 1\n[[protect]]\nname = \"x\"\nreason = \"r\"",
		"rule wildcard":     "version = 1\n[[protect]]\nname = \"x\"\nexecutable = \"node*\"\nreason = \"r\"",
		"rule bad harness":  "version = 1\n[[protect]]\nname = \"x\"\nharness = \"gpt\"\nreason = \"r\"",
		"rule bad role":     "version = 1\n[[protect]]\nname = \"x\"\nrole = \"boss\"\nreason = \"r\"",
		"rule duplicate":    "version = 1\n[[protect]]\nname = \"x\"\nrole = \"session\"\nreason = \"r\"\n[[protect]]\nname = \"x\"\nrole = \"session\"\nreason = \"r\"",
		"override self":     "version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"self\"\nreason = \"r\"",
		"override other":    "version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"other-user\"\nreason = \"r\"",
		"override unknown":  "version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"nope\"\nreason = \"r\"",
		"override noreason": "version = 1\n[[override]]\nname = \"o\"\nunprotect_class = \"gateway\"",
	}
	for name, src := range cases {
		_, err := Parse([]byte(src))
		var pe *Error
		if err == nil || !errors.As(err, &pe) {
			t.Errorf("%s: expected *Error, got %v", name, err)
		}
	}
}

func TestUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read anything")
	}
	p := filepath.Join(t.TempDir(), "policy.toml")
	if err := os.WriteFile(p, []byte("version = 1\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p, false); err == nil {
		t.Fatal("unreadable policy must fail closed")
	}
}

// FR-017: defaults must not contain host-, author- or machine-specific values.
func TestNoHostSpecificDefaults(t *testing.T) {
	srcs, _ := filepath.Glob("*.go")
	extra, _ := filepath.Glob("../classify/*.go")
	srcs = append(srcs, extra...)
	pid := regexp.MustCompile(`\b[1-9][0-9]{3,6}\b`)
	for _, f := range srcs {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{"/Users/", "/home/", "stima", "macmini", "theQuert"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains host-specific value %q", f, bad)
			}
		}
		for _, line := range strings.Split(s, "\n") {
			if strings.Contains(strings.ToLower(line), "pid") && pid.MatchString(line) && !strings.Contains(line, "//") {
				t.Errorf("%s: possible hardcoded PID: %s", f, strings.TrimSpace(line))
			}
		}
	}
}

// R8: NaN and infinite thresholds are rejected.
func TestNaNThresholdRejected(t *testing.T) {
	for _, v := range []string{"nan", "inf", "-inf"} {
		if _, err := Parse([]byte("version = 1\n[sampling]\nidle_cpu_percent = " + v + "\n")); err == nil {
			t.Errorf("%s accepted", v)
		}
	}
}

func TestExpandHome(t *testing.T) {
	p, err := Parse([]byte("version = 1\n[[protect]]\nname = \"a\"\nexecutable = \"~/bin/x\"\nreason = \"r\"\n[[protect]]\nname = \"b\"\nexecutable = \"x\"\nreason = \"r\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	p.ExpandHome("/home/op/")
	if p.Protect[0].Executable != "/home/op/bin/x" || p.Protect[1].Executable != "x" {
		t.Fatalf("expand: %+v", p.Protect)
	}
}

// Pass 24: windows that cannot resolve the idle threshold are rejected.
func TestSamplingResolution(t *testing.T) {
	for _, src := range []string{
		"version = 1\n[sampling]\nwindow = \"1ns\"\n",
		"version = 1\n[sampling]\nwindow = \"500ms\"\n",
		"version = 1\n[sampling]\nidle_cpu_percent = 0.0\n",
	} {
		if _, err := Parse([]byte(src)); err == nil {
			t.Errorf("accepted: %q", src)
		}
	}
	for _, src := range []string{
		"version = 1\n[sampling]\nwindow = \"0s\"\n",
		"version = 1\n[sampling]\nwindow = \"500ms\"\nidle_cpu_percent = 2.0\n",
		"version = 1\n[sampling]\nwindow = \"1s\"\n",
	} {
		if _, err := Parse([]byte(src)); err != nil {
			t.Errorf("rejected %q: %v", src, err)
		}
	}
	if MinWindowFor(1) != time.Second {
		t.Errorf("MinWindowFor(1) = %s", MinWindowFor(1))
	}
}
