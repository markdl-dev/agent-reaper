package capacity

import (
	"strings"
	"testing"
)

const snapshot = "12288 4096 0 normal 0 35 healthy\n"
const pair = "0 request 1 5120 60 10\n0 request 2 5120 60 10\n"

func check(t *testing.T, input string, want ...string) string {
	t.Helper()
	out, err := Replay(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q in %s", s, out)
		}
	}
	return out
}

func TestSharedBudget(t *testing.T) {
	for _, ids := range [][2]string{{"1", "2"}, {"2", "1"}} {
		out := check(t, snapshot+"0 request "+ids[0]+" 5120 60 10\n0 request "+ids[1]+" 5120 60 10",
			"budget=8192", "session="+ids[0]+" qualified", "session="+ids[1]+" waiting: disk")
		if strings.Count(out, "qualified") != 1 {
			t.Fatal(out)
		}
	}
	check(t, "12288 4096 3073 normal 0 89 healthy\n"+pair, "budget=5119", "waiting: disk")
}

func TestDeadlines(t *testing.T) {
	out := check(t, snapshot+pair+"1 request 3 100 9 5\n2 request 4 100 30 5\n3 cancel 2\n20 tick\n21 start 1 1 2 3 4",
		"session=3 waiting: behind 2", "3s session=2 cancelled", "3s session=3 qualified", "8s session=4 expired", "10s session=1 expired", "21s session=1 ignored")
	if strings.Contains(out, "session=2 qualified") {
		t.Fatal(out)
	}
	check(t, snapshot+pair+"20 tick", "10s session=2 qualified", "20s session=2 expired")
	check(t, snapshot+"0 request 1 9000 5 10\n1 request 2 10 6 2\n9 tick", "5s session=1 timed out", "5s session=2 qualified", "7s session=2 expired")
	check(t, snapshot+pair+"1 cancel 1", "1s session=2 qualified")
}

func TestHandoff(t *testing.T) {
	out := check(t, snapshot+pair+`1 start 1 42 50 0 4
2 cancel 1
3 finish 1 42 51 0 4
4 finish 1 42 50 1 4
5 finish 1 42 50 0 5
12 finish 1 42 50 0 4
13 start 2 42 51 0 4
14 finish 2 42 50 0 4`,
		"running charged=5120", "12s session=1 finished charged=0", "12s session=2 qualified", "14s session=2 ignored charged=5120")
	if strings.Count(out, "ignored") != 5 || strings.Contains(out, "expired") {
		t.Fatal(out)
	}
}

func TestPressure(t *testing.T) {
	for i, bad := range []string{"", "", "", "high", "1", "90", "unhealthy"} {
		for _, value := range []string{"?", bad} {
			if value == "" {
				continue
			}
			f := strings.Fields(snapshot)
			f[i] = value
			if out := check(t, strings.Join(f, " ")+"\n"+pair, "defer"); strings.Contains(out, "qualified") {
				t.Fatal(out)
			}
		}
	}
}

func TestInvalid(t *testing.T) {
	for _, s := range []string{"", "0 request 1 0 1 1", "0 start 1 2", "0 request 1 1 1 1\n0 request 1 1 1 1", "1 tick\n0 tick", "0 tick secret", "-1 tick", "1000000001 tick", strings.Repeat("0 tick\n", 513), strings.Repeat(" ", 65536) + "0 tick"} {
		if out, err := Replay(snapshot + s); err == nil || out != "" {
			t.Fatal("accepted invalid input")
		}
	}
}
