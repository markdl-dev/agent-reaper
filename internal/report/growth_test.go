package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
)

func growthView() monitor.View {
	v := view(true)
	v.State.Subjects = map[string]alert.SubjectState{}
	now := v.Sample.Time
	v.Growth = []monitor.GrowthTargetView{
		{Label: "caches", AlertSize: 5 << 30,
			Total:   monitor.GrowthEntry{Size: monitor.Num(12.4 * (1 << 30)), Measured: now.Add(-time.Hour), Delta: monitor.Num(5.6 * (1 << 30)), BaselineAge: 26 * 3600},
			Growers: []monitor.GrowthEntry{{Subdir: "node", Size: monitor.Num(3 << 30), Delta: monitor.Num(2 << 30)}}},
		{Label: "young", AlertSize: 5 << 30,
			Total: monitor.GrowthEntry{Size: monitor.Num(1 << 30), Measured: now.Add(-time.Hour), Delta: monitor.NoHistory("insufficient history")}},
		{Label: "locked", AlertSize: 5 << 30,
			Total: monitor.GrowthEntry{Size: monitor.Missing("measurement denied"), Status: monitor.GrowthDenied, Measured: now, Delta: monitor.Missing("measurement denied")}},
		{Label: "new", AlertSize: 5 << 30,
			Total: monitor.GrowthEntry{Size: monitor.Missing("not measured yet (watch measures every growth_interval)"), Delta: monitor.NoHistory("not measured yet")}},
	}
	v.State.Subjects[monitor.GrowthSubject("caches", "")] = alert.SubjectState{Tier: alert.Warning, Readable: true}
	v.State.Subjects[monitor.GrowthSubject("locked", "")] = alert.SubjectState{Tier: alert.OK, Readable: false}
	return v
}

func TestGrowthText(t *testing.T) {
	var b bytes.Buffer
	if err := WriteStatusText(&b, growthView(), "/Users/u"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"GROWTH    caches  12.4 GiB  +5.6 GiB in 26h (measured 1h0m0s ago)",
		"warning",
		"largest growers: node +2.0 GiB",
		"young  1.0 GiB  growth: insufficient history (measured 1h0m0s ago)",
		"locked  unavailable (measurement denied)",
		"new  unavailable (not measured yet (watch measures every growth_interval))",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("status text lacks %q:\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "young  ") && !strings.HasSuffix(strings.TrimSpace(l), "unknown") {
			t.Errorf("growth without history must show unknown: %q", l)
		}
		if strings.Contains(l, "locked  ") && !strings.HasSuffix(strings.TrimSpace(l), "unknown") {
			t.Errorf("failed measurement must show unknown: %q", l)
		}
	}
}

func TestGrowthJSON(t *testing.T) {
	var b bytes.Buffer
	if err := WriteStatusJSON(&b, growthView(), "/Users/u"); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Growth []struct {
			Label string `json:"label"`
			Total struct {
				Delta struct {
					Value float64 `json:"value"`
				} `json:"delta"`
			} `json:"total"`
		} `json:"growth"`
		States map[string]struct {
			State string `json:"state"`
		} `json:"states"`
	}
	if err := json.Unmarshal(b.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Growth) != 4 || doc.Growth[0].Label != "caches" || doc.Growth[0].Total.Delta.Value != 5.6*(1<<30) {
		t.Fatalf("growth = %+v", doc.Growth)
	}
	if doc.States["growth:caches"].State != "warning" || doc.States["growth:young"].State != "unknown" {
		t.Fatalf("states = %+v", doc.States)
	}
}

func TestGatewayLine(t *testing.T) {
	v := view(true)
	v.State.Subjects = map[string]alert.SubjectState{}
	v.Sample.Probe = &monitor.ProbeResult{Address: "http://127.0.0.1:9000/healthz", Timeout: 2, Outcome: monitor.ProbeOK, HTTPStatus: 200, Latency: 0.004, Reason: monitor.ProbeReasonOK}
	v.State.Subjects[monitor.SubjProbe] = alert.SubjectState{Tier: alert.OK, Readable: true}
	var b bytes.Buffer
	WriteStatusText(&b, v, "/Users/u")
	if !strings.Contains(b.String(), "GATEWAY   loopback GET http://127.0.0.1:9000/healthz (timeout 2s): ok, HTTP 200, 4 ms") {
		t.Fatalf("gateway line:\n%s", b.String())
	}
	v.Sample.Probe = &monitor.ProbeResult{Address: "http://[::1]:9000/readyz", Timeout: 0.5, Outcome: monitor.ProbeCritical, Latency: 0.5, Reason: monitor.ProbeReasonTimeout}
	v.State.Subjects[monitor.SubjProbe] = alert.SubjectState{Tier: alert.Critical, Readable: true}
	b.Reset()
	WriteStatusText(&b, v, "/Users/u")
	if !strings.Contains(b.String(), "loopback GET http://[::1]:9000/readyz (timeout 500ms): critical (timeout)") {
		t.Fatalf("gateway critical line:\n%s", b.String())
	}
	b.Reset()
	WriteWatchLine(&b, v, "/Users/u")
	if !strings.Contains(b.String(), "gateway critical (timeout)") {
		t.Fatalf("watch line lacks the gateway: %s", b.String())
	}
}

func TestWatchLineGrowth(t *testing.T) {
	v := growthView()
	v.GrowthRecorded = 3
	var b bytes.Buffer
	WriteWatchLine(&b, v, "/Users/u")
	if !strings.Contains(b.String(), "growth 1 warning, 3 measurement record(s) recorded") {
		t.Fatalf("watch line = %s", b.String())
	}
}

// A warning growth subject that is not in the latest view (the subdirectory
// is gone, or the target's measurement failed) still has a row, so the
// overall state is explained (FR-017).
func TestGrowthRetainedSubjectRows(t *testing.T) {
	v := growthView()
	v.State.Subjects[monitor.GrowthSubject("caches", "gone")] = alert.SubjectState{Tier: alert.Warning, Readable: true, Recovery: 1}
	v.State.Subjects[monitor.GrowthSubject("locked", "build")] = alert.SubjectState{Tier: alert.Warning, Readable: false}
	v.State.Subjects[monitor.GrowthSubject("caches", "quiet")] = alert.SubjectState{Tier: alert.OK, Readable: true}
	var b bytes.Buffer
	if err := WriteStatusText(&b, v, "/Users/u"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	var gone, build bool
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "gone") && strings.Contains(l, "not in the latest measurement") && strings.HasSuffix(strings.TrimSpace(l), "warning") {
			gone = true
		}
		if strings.Contains(l, "build") && strings.HasSuffix(strings.TrimSpace(l), "unknown (last warning)") {
			build = true
		}
		if strings.Contains(l, "quiet") {
			t.Errorf("an ok subject has a row: %q", l)
		}
	}
	if !gone || !build {
		t.Fatalf("retained growth subjects not shown (gone %v, build %v):\n%s", gone, build, out)
	}
}

// The watch line counts a target whose subdirectory warns even when its
// total does not.
func TestWatchLineGrowthCountsSubdirectories(t *testing.T) {
	v := growthView()
	v.State.Subjects[monitor.GrowthSubject("young", "node")] = alert.SubjectState{Tier: alert.Warning, Readable: true}
	var b bytes.Buffer
	WriteWatchLine(&b, v, "/Users/u")
	if !strings.Contains(b.String(), "growth 2 warning") {
		t.Fatalf("watch line = %s", b.String())
	}
}
