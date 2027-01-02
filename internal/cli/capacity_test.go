package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestCapacitySimulation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", home)
	var out, diag bytes.Buffer
	input := "12288 4096 0 normal 0 35 healthy\n0 request 1 5120 60 10\n"
	if runCapacity(strings.NewReader(input), &out, &diag) != 0 || !strings.Contains(out.String(), "Report only") {
		t.Fatal(out.String(), diag.String())
	}
	out.Reset()
	if runCapacity(strings.NewReader(input+"1 private-value"), &out, &diag) != 2 || out.Len() != 0 || strings.Contains(diag.String(), "private-value") {
		t.Fatal("invalid scenario leaked")
	}
	for _, arg := range []string{"--json", "--apply", "extra"} {
		if Main([]string{"capacity-sim", arg}, &out, &diag) != 2 {
			t.Fatal(arg)
		}
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
