package server_test

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	pipelinev1 "github.com/johnewart/pyxis/gen/pipeline/v1"
	"github.com/johnewart/pyxis/internal/pipeline"
	"github.com/johnewart/pyxis/internal/server"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
	"google.golang.org/grpc"
)

var watchScope = serverutil.Scope{TenantID: "t1"}

// countingRepo counts the run reads WatchRun does.
type countingRepo struct {
	inner    *store.PipelineRunRepo
	getRun   atomic.Int64
	attempts atomic.Int64
}

func (c *countingRepo) GetRun(ctx context.Context, sc serverutil.Scope, id string) (*store.PipelineRunRow, error) {
	c.getRun.Add(1)
	return c.inner.GetRun(ctx, sc, id)
}

func (c *countingRepo) ListRunsPage(ctx context.Context, sc serverutil.Scope, statuses []string, limit int, afterID string) ([]store.PipelineRunRow, error) {
	return c.inner.ListRunsPage(ctx, sc, statuses, limit, afterID)
}

func (c *countingRepo) ListAttempts(ctx context.Context, sc serverutil.Scope, runID string) ([]store.PipelineStepAttemptRow, error) {
	c.attempts.Add(1)
	return c.inner.ListAttempts(ctx, sc, runID)
}

type fnRunner func(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error)

func (f fnRunner) RunStep(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error) {
	return f(ctx, req)
}

// fakeWatchStream collects sent events. If sendGate is set, the first Send
// signals firstSend and then blocks until sendGate is closed.
type fakeWatchStream struct {
	grpc.ServerStream
	ctx       context.Context
	out       chan *pipelinev1.RunEvent
	sendGate  chan struct{}
	firstSend chan struct{}
	once      sync.Once
}

func (f *fakeWatchStream) Context() context.Context { return f.ctx }

func (f *fakeWatchStream) Send(ev *pipelinev1.RunEvent) error {
	if f.sendGate != nil {
		f.once.Do(func() {
			close(f.firstSend)
			<-f.sendGate
		})
	}
	f.out <- ev
	return nil
}

type watcher struct {
	stream *fakeWatchStream
	cancel context.CancelFunc
	done   chan error
}

func startWatch(t *testing.T, s *server.PipelineServer, runID string, after int64, gated bool) *watcher {
	t.Helper()
	ctx, cancel := context.WithCancel(watchScope.IncomingContext(context.Background()))
	t.Cleanup(cancel)
	st := &fakeWatchStream{ctx: ctx, out: make(chan *pipelinev1.RunEvent, 4096)}
	if gated {
		st.sendGate = make(chan struct{})
		st.firstSend = make(chan struct{})
	}
	w := &watcher{stream: st, cancel: cancel, done: make(chan error, 1)}
	go func() {
		w.done <- s.WatchRun(&pipelinev1.WatchRunRequest{RunId: runID, AfterSeq: after}, st)
	}()
	return w
}

func (w *watcher) next(t *testing.T) *pipelinev1.RunEvent {
	t.Helper()
	select {
	case ev := <-w.stream.out:
		return ev
	case err := <-w.done:
		t.Fatalf("watch ended early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for event")
	}
	return nil
}

// drain waits for the watch to end and returns every event not yet read.
func (w *watcher) drain(t *testing.T) []*pipelinev1.RunEvent {
	t.Helper()
	select {
	case err := <-w.done:
		if err != nil {
			t.Fatalf("watch: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("watch did not finish")
	}
	var evs []*pipelinev1.RunEvent
	for {
		select {
		case ev := <-w.stream.out:
			evs = append(evs, ev)
		default:
			return evs
		}
	}
}

func newWatchServer(t *testing.T, r pipeline.StepRunner, opts pipeline.Options) (*server.PipelineServer, *pipeline.Engine, *countingRepo) {
	t.Helper()
	repo := store.NewPipelineRunRepo(store.NewTestSQLite(t))
	cr := &countingRepo{inner: repo}
	e := pipeline.New(repo, r, opts)
	return &server.PipelineServer{Engine: e, Repo: cr}, e, cr
}

func threeSteps() pipeline.Definition {
	return pipeline.Definition{Steps: []pipeline.Step{
		{Name: "a", Prompt: "a"}, {Name: "b", Prompt: "b"}, {Name: "c", Prompt: "c"},
	}}
}

func fanDef() pipeline.Definition {
	return pipeline.Definition{Steps: []pipeline.Step{{
		Name: "fan", Kind: pipeline.StepKindFanOut,
		FanOut: &pipeline.FanOut{ListField: "items", MaxParallel: 2, Child: &pipeline.Step{Name: "child", Prompt: "do", RetryLimit: 1}},
	}}}
}

func fanInput(n int) string {
	xs := make([]int, n)
	for i := range xs {
		xs[i] = i
	}
	b, _ := json.Marshal(map[string]any{"items": xs})
	return string(b)
}

func isFinal(st pipelinev1.RunStatus) bool {
	return st == pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED || st == pipelinev1.RunStatus_RUN_STATUS_FAILED || st == pipelinev1.RunStatus_RUN_STATUS_CANCELED
}

// finals collects each attempt's final status from snapshots and attempt events.
func finals(evs []*pipelinev1.RunEvent, into map[string]pipelinev1.RunStatus) {
	for _, ev := range evs {
		for _, a := range ev.GetSnapshot().GetAttempts() {
			if isFinal(a.GetStatus()) {
				into[stepKey(a)] = a.GetStatus()
			}
		}
		if a := ev.GetAttempt(); a != nil && isFinal(a.GetStatus()) {
			into[stepKey(a)] = a.GetStatus()
		}
	}
}

func stepKey(a *pipelinev1.StepAttempt) string {
	b, _ := json.Marshal([]any{a.GetStepIndex(), a.GetStepName(), a.GetAttempt()})
	return string(b)
}

func TestWatchRunNoPeriodicReloads(t *testing.T) {
	for _, tc := range []struct {
		name  string
		def   pipeline.Definition
		input string
	}{
		{"multi-step", threeSteps(), ""},
		{"fan-out", fanDef(), fanInput(4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := make(chan struct{})
			r := fnRunner(func(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error) {
				select {
				case <-gate:
				case <-ctx.Done():
					return pipeline.StepResult{}, ctx.Err()
				}
				time.Sleep(300 * time.Millisecond)
				return pipeline.StepResult{OutputJSON: `{"items":[1,2]}`}, nil
			})
			s, e, cr := newWatchServer(t, r, pipeline.Options{})
			if err := e.StartRun(context.Background(), watchScope, "r1", "p", tc.def, tc.input, nil); err != nil {
				t.Fatal(err)
			}
			w := startWatch(t, s, "r1", 0, false)
			if ev := w.next(t); ev.GetSnapshot() == nil {
				t.Fatalf("first event is not a snapshot: %v", ev)
			}
			close(gate)
			evs := w.drain(t)
			if len(evs) == 0 || !isFinal(evs[len(evs)-1].GetRunStatus()) {
				t.Fatalf("last event not terminal: %v", evs)
			}
			// Only the initial snapshot may read the run.
			if g, a := cr.getRun.Load(), cr.attempts.Load(); g > 1 || a > 1 {
				t.Fatalf("run reloads: GetRun=%d ListAttempts=%d, want at most 1 each", g, a)
			}
		})
	}
}

func TestWatchRunSlowSubscriberSnapshot(t *testing.T) {
	started := make(chan struct{})
	r := fnRunner(func(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error) {
		select {
		case <-started:
		case <-ctx.Done():
			return pipeline.StepResult{}, ctx.Err()
		}
		return pipeline.StepResult{OutputJSON: `{"ok":true}`}, nil
	})
	s, e, _ := newWatchServer(t, r, pipeline.Options{EventBuffer: 2})
	if err := e.StartRun(context.Background(), watchScope, "r1", "p", fanDef(), fanInput(6), nil); err != nil {
		t.Fatal(err)
	}
	w := startWatch(t, s, "r1", 0, true)
	select {
	case <-w.stream.firstSend:
	case <-time.After(10 * time.Second):
		t.Fatal("watch never sent")
	}
	close(started)
	waitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.Wait(waitCtx, "r1"); err != nil {
		t.Fatal(err)
	}
	close(w.stream.sendGate)
	evs := w.drain(t)
	snaps := 0
	for _, ev := range evs {
		if ev.GetSnapshot() != nil {
			snaps++
		}
	}
	// The blocked first send is the first snapshot; a lag adds a second.
	if snaps < 2 {
		t.Fatalf("no fresh snapshot after lag: %d snapshots in %d events", snaps, len(evs))
	}
	got := map[string]pipelinev1.RunStatus{}
	finals(evs, got)
	// 6 children plus the fan-out step attempt must all be known as final.
	if len(got) < 7 {
		t.Fatalf("final attempt statuses known = %d, want >= 7: %v", len(got), got)
	}
	last := evs[len(evs)-1]
	if last.GetRunStatus() != pipelinev1.RunStatus_RUN_STATUS_SUCCEEDED {
		t.Fatalf("last status = %v", last.GetRunStatus())
	}
}

func blockOnC(gate chan struct{}) fnRunner {
	return func(ctx context.Context, req pipeline.StepRequest) (pipeline.StepResult, error) {
		if req.StepName == "c" {
			select {
			case <-gate:
			case <-ctx.Done():
				return pipeline.StepResult{}, ctx.Err()
			}
		}
		return pipeline.StepResult{OutputJSON: `{"ok":true}`}, nil
	}
}

func TestWatchRunResumeAfterSeq(t *testing.T) {
	gate := make(chan struct{})
	s, e, _ := newWatchServer(t, blockOnC(gate), pipeline.Options{})
	if err := e.StartRun(context.Background(), watchScope, "r1", "p", threeSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	w1 := startWatch(t, s, "r1", 0, false)
	var seen []*pipelinev1.RunEvent
	var lastSeq int64
	// Read until step b has finished.
	for {
		ev := w1.next(t)
		seen = append(seen, ev)
		if ev.GetSeq() > lastSeq {
			lastSeq = ev.GetSeq()
		}
		if a := ev.GetAttempt(); a != nil && a.GetStepName() == "b" && isFinal(a.GetStatus()) {
			break
		}
	}
	w1.cancel()
	<-w1.done
	if lastSeq == 0 {
		t.Fatal("events carry no seq")
	}

	w2 := startWatch(t, s, "r1", lastSeq, false)
	close(gate)
	rest := w2.drain(t)
	if len(rest) == 0 {
		t.Fatal("no events after resume")
	}
	for _, ev := range rest {
		if ev.GetSnapshot() != nil {
			t.Fatalf("resume sent a snapshot: %v", ev)
		}
		if ev.GetFanOutProgress() == nil && ev.GetSeq() <= lastSeq {
			t.Fatalf("duplicate or old seq %d (after %d)", ev.GetSeq(), lastSeq)
		}
	}
	finalsSeen := map[string]int{}
	for _, ev := range append(seen, rest...) {
		if a := ev.GetAttempt(); a != nil && isFinal(a.GetStatus()) {
			finalsSeen[stepKey(a)]++
		}
	}
	if len(finalsSeen) != 3 {
		t.Fatalf("final attempt statuses = %v, want 3", finalsSeen)
	}
	for k, n := range finalsSeen {
		if n != 1 {
			t.Fatalf("attempt %s final delivered %d times", k, n)
		}
	}
}

func TestWatchRunStaleAfterSeqGetsSnapshot(t *testing.T) {
	gate := make(chan struct{})
	s, e, _ := newWatchServer(t, blockOnC(gate), pipeline.Options{EventRing: 2})
	if err := e.StartRun(context.Background(), watchScope, "r1", "p", threeSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	w1 := startWatch(t, s, "r1", 0, false)
	for {
		ev := w1.next(t)
		if a := ev.GetAttempt(); a != nil && a.GetStepName() == "c" {
			break
		}
	}
	w1.cancel()
	<-w1.done

	w2 := startWatch(t, s, "r1", 1, false)
	if ev := w2.next(t); ev.GetSnapshot() == nil {
		t.Fatalf("stale after_seq did not get a snapshot: %v", ev)
	}
	close(gate)
	w2.drain(t)
}
