package execute

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/audit"
	"github.com/markdl-dev/agent-reaper/internal/proc"
)

type denyAddWatcher struct{ fakeWatcher }

func (denyAddWatcher) Add(int) error { return errors.New("operation not permitted") }

// Pass-2 finding: a denied watch registration is a capability refusal found
// before authorization can consume the plan.
func TestRunProbesWatchBeforeConsuming(t *testing.T) {
	f := newAuthFixture(t)
	cfg := Config{State: f.sd, Ledger: f.l, Policy: f.pol, Collector: proc.FakeCollector{}, UID: 501,
		Now:        func() time.Time { return authNow },
		NewWatcher: func() (Watcher, error) { return &denyAddWatcher{}, nil },
		Prober:     &fakeProber{}, Signaller: &fakeSignaller{}}
	_, err := Run(context.Background(), cfg, Request{PlanID: f.p.ID, Digest: f.digest})
	var ref *Refusal
	if !errors.As(err, &ref) || !strings.Contains(ref.Reason, "not permitted") {
		t.Fatalf("err = %v, want capability refusal", err)
	}
	lg, _ := f.l.Read()
	pi := lg.Plans()[f.p.ID]
	if pi.Consumed() || pi.Status(authNow) != audit.StatusPending {
		t.Fatalf("plan consumed by a refused apply: %+v", pi)
	}
}
