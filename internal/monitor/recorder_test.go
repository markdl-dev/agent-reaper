package monitor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/alert"
	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/state"
)

func privateState(t *testing.T) *state.Dir {
	t.Helper()
	p := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := state.Open(p, false)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func recorder(d *state.Dir) *Recorder {
	return &Recorder{Dir: d, Params: alert.Params{ClearSamples: 2, Cooldown: time.Hour, MaxGap: 5 * time.Minute},
		Interval: time.Minute, Retention: 14 * 24 * time.Hour, Cap: 64 << 20, Window: 2 * time.Hour}
}

func loadObs(v float64) []alert.Observation {
	r := alert.Rule{Direction: alert.Higher, Warning: f64(2), Critical: f64(4), Margin: 0.1}
	return []alert.Observation{numeric(SubjLoad, r, v)}
}

func at(i int) Sample {
	s := healthy()
	s.Time = fixedNow.Add(time.Duration(i) * time.Minute)
	return s
}

func TestRecorderAppendsAndCarriesState(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	res := r.Record(at(0), loadObs(2.5))
	if !res.Recorded || len(res.Events) != 1 || res.Events[0].To != "warning" {
		t.Fatalf("first = %+v", res)
	}
	res = r.Record(at(1), loadObs(2.5))
	if !res.Recorded || len(res.Events) != 0 || res.State.Subjects[SubjLoad].Tier != alert.Warning {
		t.Fatalf("second (state re-read from history) = %+v", res)
	}
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if !v.Available || v.Records != 2 || v.Latest == nil || v.Latest.Interval != 60 || len(v.Events) != 1 {
		t.Fatalf("history = %+v", v)
	}
}

func TestRecorderLockBusyRecordsNothing(t *testing.T) {
	d := privateState(t)
	lock, err := d.Lock()
	if err != nil {
		t.Fatal(err)
	}
	res := recorder(d).Record(at(0), loadObs(2.5))
	lock.Release()
	if res.Recorded || !strings.Contains(res.Reason, "busy") {
		t.Fatalf("busy = %+v", res)
	}
	if _, err := os.Lstat(filepath.Join(d.Path, history.DirName)); !os.IsNotExist(err) {
		t.Fatal("history created while the lock was busy")
	}
}

func TestRecorderHistoryCheckFailureWritesNothing(t *testing.T) {
	d := privateState(t)
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("x\n"), 0o600)
	os.Mkdir(filepath.Join(d.Path, history.DirName), 0o700)
	name := "s-" + fixedNow.Format("20060102") + "-0001.jsonl"
	if err := os.Link(outside, filepath.Join(d.Path, history.DirName, name)); err != nil {
		t.Fatal(err)
	}
	res := recorder(d).Record(at(0), loadObs(2.5))
	if res.Recorded || !strings.Contains(res.Reason, "checks") {
		t.Fatalf("hard-linked segment = %+v", res)
	}
	if b, _ := os.ReadFile(outside); string(b) != "x\n" {
		t.Fatalf("outside file modified: %q", b)
	}
}

// Concurrent recorders on one state directory never duplicate events or lose
// recovery counts: transitions are computed from the state re-read under the
// lock.
func TestConcurrentRecorders(t *testing.T) {
	d := privateState(t)
	r := recorder(d)
	r.Record(at(0), loadObs(2.5)) // warning
	var wg sync.WaitGroup
	var mu sync.Mutex
	recorded := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for try := 0; try < 200; try++ {
				if res := r.Record(at(1), loadObs(2.5)); res.Recorded {
					mu.Lock()
					recorded++
					mu.Unlock()
					return
				}
				time.Sleep(5 * time.Millisecond)
			}
		}(i)
	}
	wg.Wait()
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if recorded != 8 || v.Records != 9 {
		t.Fatalf("recorded %d, history records %d", recorded, v.Records)
	}
	if len(v.Events) != 1 {
		t.Fatalf("events = %+v, want only the initial warning", v.Events)
	}
}

// Review pass 1: a segment failing its checks makes history unavailable for
// display, with the reason.
func TestLoadHistoryRefusedIsUnavailable(t *testing.T) {
	d := privateState(t)
	recorder(d).Record(at(0), loadObs(1))
	seg := filepath.Join(d.Path, history.DirName, "s-"+fixedNow.Format("20060102")+"-0001.jsonl")
	os.Chmod(seg, 0o644)
	v := OpenHistory(d.Path, fixedNow.Add(-time.Hour), fixedNow.Add(time.Hour))
	if v.Available || !strings.Contains(v.Reason, "failed its checks") || len(v.Refused) != 1 {
		t.Fatalf("history view = %+v", v)
	}
}

func TestSamplePlatformIncludesArch(t *testing.T) {
	src := darwinFake()
	src.GOARCH = "arm64"
	if s := collector(src).Collect(context.Background()); s.Platform != "darwin/arm64" {
		t.Fatalf("platform = %q", s.Platform)
	}
}
