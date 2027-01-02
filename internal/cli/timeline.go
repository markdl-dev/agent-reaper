package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/markdl-dev/agent-reaper/internal/history"
	"github.com/markdl-dev/agent-reaper/internal/hygiene"
	"github.com/markdl-dev/agent-reaper/internal/monitor"
	"github.com/markdl-dev/agent-reaper/internal/policy"
	"github.com/markdl-dev/agent-reaper/internal/state"
	"github.com/markdl-dev/agent-reaper/internal/timeline"
)

func runTimeline(o *options, out, stderr io.Writer) int {
	defer catchBrokenPipe()()
	if o.cmd == "timeline-task" {
		task, ok := timeline.ParentTask()
		if !ok {
			fmt.Fprintln(stderr, "task identifiers or parent unavailable")
			return ExitRuntime
		}
		return writeJSON(out, stderr, []timeline.Task{task})
	}
	return runTimelineQuery(o, out, stderr, func(ctx context.Context) ([]timeline.Frame, error) {
		sd, err := openStateDir(o, false)
		if err != nil || sd == nil {
			return nil, err
		}
		return (timeline.Store{Dir: sd}).Read(ctx)
	})
}

func runTimelineQuery(o *options, out, stderr io.Writer, read func(context.Context) ([]timeline.Frame, error)) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// A filesystem call can outlive cancellation. Give the whole command
	// one deadline and discard any late result before it reaches stdout.
	ok := runBeforeDeadline(ctx, func() bool {
		rows, err := read(ctx)
		if err != nil || rows == nil || ctx.Err() != nil {
			return false
		}
		result, err := timeline.Query(rows, o.incident)
		if err != nil || ctx.Err() != nil {
			return false
		}
		var buf bytes.Buffer
		if o.json {
			if writeJSON(&buf, io.Discard, result) != ExitOK {
				return false
			}
		} else if result.Text(&buf) != nil {
			return false
		}
		if ctx.Err() != nil {
			return false
		}
		_, err = buf.WriteTo(out)
		return err == nil
	})
	if !ok {
		runBeforeDeadline(ctx, func() bool {
			_, err := fmt.Fprintln(stderr, "timeline or incident unavailable")
			return err == nil
		})
		return ExitRuntime
	}
	return ExitOK
}

type timelineSession struct {
	store   timeline.Store
	tracker timeline.Tracker
	boot    string
	pending chan *monitor.TimelineHealth
	missed  bool
}

func (l *lossSampler) configure(sd *state.Dir, source string, bootID func() string) {
	l.detail = true
	l.session = &timelineSession{
		store:   timeline.Store{Dir: sd},
		tracker: timeline.Tracker{Source: source, BootID: bootID},
	}
}

func (s *timelineSession) stateID() hygiene.FileID {
	dev, ino, err := state.PrivateDirIdentity(s.store.Dir.Path)
	if err != nil {
		return hygiene.FileID{}
	}
	return hygiene.FileID{Device: dev, Inode: ino}
}

// A bind mount can expose a recorder directory without exposing its
// parent. Both directories are optional until their first write.
func (s *timelineSession) recorderIDs(ctx context.Context) []hygiene.FileID {
	root := s.stateID()
	if root == (hygiene.FileID{}) {
		return nil
	}
	// Keep a slot for each name. Moving the only child from one
	// recorder name to the other leaves the set of inodes unchanged.
	names := [...]string{timeline.DirName, history.DirName}
	ids := make([]hygiene.FileID, 1+len(names))
	ids[0] = root
	for i, name := range names {
		if ctx.Err() != nil {
			return nil
		}
		dev, ino, err := state.PrivateDirIdentity(filepath.Join(s.store.Dir.Path, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil
		}
		ids[i+1] = hygiene.FileID{Device: dev, Inode: ino}
	}
	return ids
}

// Subsamples cover short-lived allocation between host samples. Only
// changed observations need an extra SQLite transaction. Leave room for
// the next host collection and never catch up by running a burst.
func (l *lossSampler) between(ctx context.Context, targets []policy.LossTarget, next time.Time) {
	for len(targets) > 0 && l.session.boot != "" && time.Until(next) > 5*time.Second {
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
		l.collect(ctx, targets, 100*time.Millisecond)
		l.record(ctx, monitor.View{}, true)
	}
}

func (l *lossSampler) record(ctx context.Context, v monitor.View, filesOnly bool) *monitor.TimelineHealth {
	s := l.session
	if !filesOnly {
		s.boot = v.Sample.Boot
	}
	if s.pending != nil {
		select {
		case <-s.pending:
			s.pending = nil
		default:
			s.missed = true
			return &monitor.TimelineHealth{Status: "blocked"}
		}
	}
	if s.boot == "" || l.unsafeState {
		s.missed = true
		return &monitor.TimelineHealth{Status: "identity_unavailable"}
	}
	f := timeline.NewFrame(v.Sample, v.LossAlerts)
	if filesOnly {
		f = timeline.NewFrame(monitor.Sample{Time: time.Now(), Boot: s.boot}, nil)
		f.FilesOnly = true
		f.Gaps = nil
	}
	pass := l.pass
	missed := s.missed
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	done := make(chan *monitor.TimelineHealth, 1)
	s.pending = done
	go func() {
		if s.stateID() == (hygiene.FileID{}) || filesOnly && !s.tracker.SameBoot(&f) {
			done <- &monitor.TimelineHealth{Status: "identity_unavailable"}
			return
		}
		if missed {
			f.Gaps = append(f.Gaps, "sample_gap")
		}
		changed := s.tracker.Observe(bounded, &f, pass)
		h := &monitor.TimelineHealth{Changes: len(f.Changes), Gaps: f.Gaps, Recovered: pass.Recovered, Status: "unchanged"}
		if !filesOnly || missed || changed {
			h.Status = s.store.Append(bounded, f)
		}
		done <- h
	}()
	select {
	case h := <-done:
		s.pending = nil
		if h.Status != "unchanged" {
			s.missed = h.Status != "recorded"
		}
		return h
	case <-bounded.Done():
		s.missed = true
		return &monitor.TimelineHealth{Status: "timeout"}
	}
}
