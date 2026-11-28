package proc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseCPUTime(t *testing.T) {
	cases := map[string]time.Duration{
		"0:00.00":     0,
		"0:01.50":     1500 * time.Millisecond,
		"12:03.25":    12*time.Minute + 3250*time.Millisecond,
		"1:02:03":     time.Hour + 2*time.Minute + 3*time.Second,
		"2-01:00:00":  49 * time.Hour,
		"123:45.67":   123*time.Minute + 45670*time.Millisecond,
		"00:00:01.00": time.Second,
	}
	for in, want := range cases {
		got, err := ParseCPUTime(in)
		if err != nil || got.Round(time.Millisecond) != want {
			t.Errorf("ParseCPUTime(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "1", "x:00", "1-2-3:00"} {
		if _, err := ParseCPUTime(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

func TestParsePSSamples(t *testing.T) {
	out := []byte("    1  12345   0:10.00\n  42   2048   1:00.50\n garbage line\n")
	s, err := parsePSSamples(out)
	if err != nil {
		t.Fatal(err)
	}
	if s[42].RSSKiB != 2048 || s[42].CPU != 60500*time.Millisecond {
		t.Fatalf("bad sample: %+v", s[42])
	}
	if _, err := parsePSSamples([]byte("nothing\n")); err == nil {
		t.Fatal("expected error for empty parse")
	}
}

func TestCPUPercentOver(t *testing.T) {
	if got := CPUPercentOver(500*time.Millisecond, time.Second); got < 49.9 || got > 50.1 {
		t.Fatalf("got %v", got)
	}
	// A longer real interval than the nominal window must lower the estimate.
	if got := CPUPercentOver(500*time.Millisecond, 2*time.Second); got > 25.1 {
		t.Fatalf("elapsed not used: %v", got)
	}
	if CPUPercentOver(-time.Second, time.Second) != 0 || CPUPercentOver(time.Second, 0) != 0 {
		t.Fatal("non-positive inputs must yield 0")
	}
}

func TestSameImage(t *testing.T) {
	cases := []struct {
		cb, ca, eb, ea string
		trusted, want  bool
	}{
		{"node", "node", "/a/node", "/a/node", true, true},
		{"node", "sleep", "/a/node", "/bin/sleep", true, false},
		{"node", "node", "/a/node", "/b/node", true, false},
		{"node", "node", "", "/b/node", true, true},
		{"node", "sleep", "", "", true, false},
		// linux: comm is mutable, so a title change with the same exe is not an exec
		{"node", "worker-1", "/a/node", "/a/node", false, true},
		{"node", "node", "/a/node", "/bin/sleep", false, false},
		// linux without executables falls back to comm
		{"node", "sleep", "", "", false, false},
	}
	for _, c := range cases {
		if got := SameImage(c.cb, c.ca, c.eb, c.ea, c.trusted); got != c.want {
			t.Errorf("SameImage(%+v) = %v", c, got)
		}
	}
}

func TestParseLaunchctlList(t *testing.T) {
	out := []byte("PID\tStatus\tLabel\n123\t0\tai.example.gateway\n-\t0\tcom.example.idle\n456\t-9\tapplication.com.example.App.1\n")
	m, err := parseLaunchctlList(out)
	if err != nil {
		t.Fatal(err)
	}
	if m[123] != "ai.example.gateway" || m[456] != "application.com.example.App.1" || len(m) != 2 {
		t.Fatalf("bad map: %v", m)
	}
}

// Pass 5: tick conversion does not overflow on multi-year uptimes.
func TestTicksToDurationHz(t *testing.T) {
	if got := TicksToDurationHz(150, 100); got != 1500*time.Millisecond {
		t.Errorf("got %v", got)
	}
	tenYears := uint64(10 * 365 * 24 * 3600 * 100) // ticks at 100 Hz
	got := TicksToDurationHz(tenYears, 100)
	if got <= 0 || got.Hours() < 87_000 {
		t.Errorf("overflowed: %v", got)
	}
}

// Pass 14: unexpected launchctl output is an error (service map fails closed).
func TestParseLaunchctlListStrict(t *testing.T) {
	for _, bad := range []string{"", "garbage\n", "PID Status Label\nnot a row\n", "PID\tStatus\tLabel\nabc\t0\tx\n", "PID\tStatus\tLabel\n12\tz\tx\n"} {
		if _, err := parseLaunchctlList([]byte(bad)); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
	if m, err := parseLaunchctlList([]byte("PID\tStatus\tLabel\n")); err != nil || len(m) != 0 {
		t.Errorf("header-only must be valid and empty: %v %v", m, err)
	}
}

// Pass 18: sensitive values never format or marshal.
func TestSensitiveNeverRenders(t *testing.T) {
	s := Sensitive{"tool", "--password", "hunter2"}
	b, _ := json.Marshal(struct{ A Sensitive }{s})
	for _, out := range []string{fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s", s, s, s, s), string(b)} {
		if strings.Contains(out, "hunter2") {
			t.Errorf("leak: %q", out)
		}
	}
}

// Pass 23: Linux's deleted-executable suffix is normalised.
func TestNormalizeLinuxExe(t *testing.T) {
	if got := NormalizeLinuxExe("/usr/bin/codex (deleted)"); got != "/usr/bin/codex" {
		t.Errorf("got %q", got)
	}
	if got := NormalizeLinuxExe("/usr/bin/node"); got != "/usr/bin/node" {
		t.Errorf("got %q", got)
	}
}
