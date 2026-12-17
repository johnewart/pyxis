package pipeline

import (
	"context"
	"testing"
)

func drainEvents(ch <-chan Event) []Event {
	var out []Event
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}

func TestEngineEventPerWrite(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		if req.StepIndex == 0 {
			return StepResult{OutputJSON: `{"items":[1,2]}`}, nil
		}
		return StepResult{OutputJSON: `{"v":1}`}, nil
	}}
	e := New(newRepo(t), fr, Options{})
	sub := e.SubscribeEvents("r1", 0)
	defer sub.Cancel()
	def := Definition{Steps: []Step{
		{Name: "a", Prompt: "a"},
		{Name: "fan", Kind: StepKindFanOut, FanOut: &FanOut{ListField: "items", Child: &Step{Name: "c", Prompt: "c"}}},
	}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, `{}`, nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	evs := drainEvents(sub.Events)
	// run create; step a: create+update attempt, run update; fan_out: parent
	// create, 2x(child create+update), parent update, run update; run finish.
	if want := 1 + 3 + (1 + 4 + 1 + 1) + 1; len(evs) != want {
		t.Fatalf("got %d events, want %d", len(evs), want)
	}
	for i, ev := range evs {
		if ev.Seq != int64(i+1) {
			t.Fatalf("event %d seq = %d", i, ev.Seq)
		}
	}
	if evs[0].Kind != EventRun || evs[len(evs)-1].Kind != EventRun || evs[len(evs)-1].Run.Status != "succeeded" {
		t.Fatalf("unexpected first/last events: %+v %+v", evs[0], evs[len(evs)-1])
	}
	children := 0
	for _, ev := range evs {
		if ev.Kind == EventAttempt && ev.Attempt.StepIndex >= childIndexBase && ev.Attempt.Status == "succeeded" {
			children++
			if ev.OutputJSON != `{"v":1}` {
				t.Fatalf("child output = %q", ev.OutputJSON)
			}
		}
	}
	if children != 2 {
		t.Fatalf("finished child events = %d", children)
	}
}

func TestEngineEventCarriesReasons(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{Reasons: []string{"bad"}}, nil
	}}
	e := New(newRepo(t), fr, Options{MaxNoProgress: 1})
	sub := e.SubscribeEvents("r1", 0)
	defer sub.Cancel()
	if err := e.StartRun(context.Background(), testScope, "r1", "p", twoSteps(), `{}`, nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	found := false
	for _, ev := range drainEvents(sub.Events) {
		if ev.Kind == EventAttempt && ev.Attempt.Status == "failed" && len(ev.Reasons) == 1 && ev.Reasons[0] == "bad" {
			found = true
		}
	}
	if !found {
		t.Fatal("no failed attempt event with reasons")
	}
}

func TestEngineEventResumeAndStale(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{}`}, nil
	}}
	e := New(newRepo(t), fr, Options{})
	e.eventRing = 3
	live := e.SubscribeEvents("r1", 0)
	defer live.Cancel()
	if err := e.StartRun(context.Background(), testScope, "r1", "p", twoSteps(), `{}`, nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	// The bus closes with the run; a stale afterSeq on a fresh bus is not ok.
	late := e.SubscribeEvents("r1", 5)
	defer late.Cancel()
	if late.OK {
		t.Fatal("afterSeq beyond a fresh bus must not be ok")
	}

	// Active bus with a small ring.
	e2 := New(newRepo(t), fr, Options{})
	e2.eventRing = 3
	e2.mu.Lock()
	for i := 0; i < 6; i++ {
		e2.publishLocked(Event{RunID: "x", Kind: EventRun})
	}
	e2.mu.Unlock()
	if s := e2.SubscribeEvents("x", 1); s.OK {
		t.Fatal("stale afterSeq must not be ok")
	}
	s := e2.SubscribeEvents("x", 4)
	if !s.OK || len(s.Replay) != 2 || s.Replay[0].Seq != 5 || s.Replay[1].Seq != 6 {
		t.Fatalf("resume = %+v", s)
	}
}

func TestEngineEventLaggedSubscriber(t *testing.T) {
	e := New(newRepo(t), &fakeRunner{}, Options{})
	e.eventBuf = 2
	sub := e.SubscribeEvents("x", 0)
	defer sub.Cancel()
	e.mu.Lock()
	for i := 0; i < 3; i++ {
		e.publishLocked(Event{RunID: "x", Kind: EventAttempt})
	}
	e.mu.Unlock()
	select {
	case <-sub.Lagged:
	default:
		t.Fatal("subscriber not flagged as lagged")
	}
	if n := len(drainEvents(sub.Events)); n != 2 {
		t.Fatalf("buffered events = %d", n)
	}
}
