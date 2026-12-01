package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/policy"
)

const zprintOut = `                            elem         cur         max        cur         max         cur  alloc  alloc    
zone name                   size        size        size      #elts       #elts       inuse   size  count    
-------------------------------------------------------------------------------------------------------------
data.kalloc.1024            1024          0K          0K          0           0      360214     0K      0   
data_shared.kalloc.1024     1024          0K          0K          0           0         512     0K      0   
early.kalloc.1024           1024          0K          0K          0           0         119     0K      0   
kalloc.1024                 1024          0K          0K          0           0         984     0K      0   
`

// T039 / FR-009: the larger in-use count of data.kalloc.1024 and
// data_shared.kalloc.1024; absent zones are unavailable, never 0.
func TestParseZprint(t *testing.T) {
	n, err := parseZprint([]byte(zprintOut))
	if err != nil || n != 360214 {
		t.Fatalf("count = %d %v", n, err)
	}
	swapped := strings.Replace(strings.Replace(zprintOut, "360214", "12", 1), "   512", "99999", 1)
	if n, err := parseZprint([]byte(swapped)); err != nil || n != 99999 {
		t.Fatalf("shared larger = %d %v", n, err)
	}
	if _, err := parseZprint([]byte("zone name\nother.zone 1 0K 0K 0 0 5 0K 0\n")); err == nil || !strings.Contains(err.Error(), "zone not present") {
		t.Fatalf("absent zone: err = %v", err)
	}
	if _, err := parseZprint([]byte("data.kalloc.1024 1024 0K 0K 0 0 x 0K 0\n")); err == nil {
		t.Fatal("garbled count accepted")
	}
}

func TestCollectKernelZone(t *testing.T) {
	src := darwinFake()
	h := src.Helper
	src.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
		if n == "zprint" {
			return []byte(zprintOut), nil
		}
		return h(ctx, n, d, m, a...)
	}
	s := collector(src).Collect(context.Background())
	if !s.KernelZone.Count.OK() || s.KernelZone.Count.Num != 360214 || s.KernelZone.Label != KernelZoneLabel {
		t.Fatalf("kernel zone = %+v", s.KernelZone)
	}
	src.Helper = func(ctx context.Context, n string, d time.Duration, m int, a ...string) ([]byte, error) {
		if n == "zprint" {
			return nil, errors.New("operation not permitted")
		}
		return h(ctx, n, d, m, a...)
	}
	if s := collector(src).Collect(context.Background()); s.KernelZone.Count.OK() || s.KernelZone.Count.Reason == "" || s.KernelZone.Count.Num != 0 {
		t.Fatalf("denied zprint = %+v", s.KernelZone)
	}
	if s := collector(linuxFake()).Collect(context.Background()); s.KernelZone.Count.Avail != NotApplicable {
		t.Fatalf("linux kernel zone = %+v", s.KernelZone)
	}
}

func kz(t time.Time, boot string, n float64) Sample {
	s := healthy()
	s.Time, s.Boot = t, boot
	s.KernelZone = KernelZone{Count: Num(n), Label: KernelZoneLabel}
	return s
}

// Rate within the same boot only; a falling count is insufficient history.
func TestKernelZoneRate(t *testing.T) {
	now := fixedNow
	d := Derive(kz(now, "b", 1100), []Sample{kz(now.Add(-30*time.Minute), "b", 1000)}, time.Hour)
	if !d.KernelZoneRate.OK() || d.KernelZoneRate.Num != 200 {
		t.Fatalf("rate = %+v, want 200/h", d.KernelZoneRate)
	}
	if d := Derive(kz(now, "b2", 1100), []Sample{kz(now.Add(-30*time.Minute), "b", 1000)}, time.Hour); d.KernelZoneRate.Avail != InsufficientHx {
		t.Fatalf("other boot = %+v", d.KernelZoneRate)
	}
	if d := Derive(kz(now, "b", 900), []Sample{kz(now.Add(-30*time.Minute), "b", 1000)}, time.Hour); d.KernelZoneRate.Avail != InsufficientHx || d.KernelZoneRate.Num < 0 {
		t.Fatalf("falling count = %+v", d.KernelZoneRate)
	}
}

// Default policy: no kernel-zone alert; configured thresholds are evaluated.
func TestKernelZoneAlertOnlyWhenConfigured(t *testing.T) {
	s := kz(fixedNow, "b", 5e6)
	d := Derived{SwapoutsGrew: Cat("no"), KernelZoneRate: Num(30000)}
	if _, ok := byS(Observe(s, d, defaults(), 0.1))[SubjKernelZone]; ok {
		t.Fatal("kernel zone observed with default policy")
	}
	th := defaults()
	cw := 4e6
	th.KernelZoneCountWarning = &cw
	if o := byS(Observe(s, d, th, 0.1))[SubjKernelZone]; tier(o) != "warning" || o.Host {
		t.Fatalf("configured count threshold = %+v", o)
	}
	th = defaults()
	rw := 20000.0
	th.KernelZoneRateWarning = &rw
	s.KernelZone.Count = Num(10)
	if o := byS(Observe(s, d, th, 0.1))[SubjKernelZone]; tier(o) != "warning" {
		t.Fatalf("configured rate threshold = %+v", o)
	}
}

// H26: JSON carries the unverified-hypothesis label.
func TestKernelZoneJSONLabel(t *testing.T) {
	b, _ := json.Marshal(kz(fixedNow, "b", 1).KernelZone)
	if !strings.Contains(string(b), "unverified upstream hypothesis") {
		t.Fatalf("json = %s", b)
	}
	_ = policy.Default()
}
