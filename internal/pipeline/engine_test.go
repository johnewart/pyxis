package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
)

var testScope = serverutil.Scope{TenantID: "t1"}

type fakeRunner struct {
	mu      sync.Mutex
	reqs    []StepRequest
	fn      func(ctx context.Context, req StepRequest) (StepResult, error)
	started chan struct{}
}

func (f *fakeRunner) RunStep(ctx context.Context, req StepRequest) (StepResult, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	return f.fn(ctx, req)
}

func (f *fakeRunner) requests() []StepRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]StepRequest(nil), f.reqs...)
}

func newRepo(t *testing.T) *store.PipelineRunRepo {
	t.Helper()
	return store.NewPipelineRunRepo(store.NewTestSQLite(t))
}

func waitRun(t *testing.T, e *Engine, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.Wait(ctx, id); err != nil {
		t.Fatalf("wait: %v", err)
	}
}

func twoSteps() Definition {
	return Definition{Steps: []Step{{Name: "a", Prompt: "do a"}, {Name: "b", Prompt: "do b"}}}
}

func TestEngine_TwoTypedSteps_PassOutputForward(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		if req.StepIndex == 0 {
			return StepResult{OutputJSON: `{"x":1}`}, nil
		}
		return StepResult{OutputJSON: `{"y":2}`}, nil
	}}
	e := New(repo, fr, Options{})
	xs := &OutputSchema{JSONSchema: `{"type":"object","required":["x"],"properties":{"x":{"type":"integer"}}}`, Name: "X"}
	ys := &OutputSchema{JSONSchema: `{"type":"object","required":["y"],"properties":{"y":{"type":"integer"}}}`, Name: "Y"}
	def := Definition{Steps: []Step{
		{Name: "a", Prompt: "do a", Output: xs, InputSchemaJSON: `{"type":"object","required":["in"]}`},
		{Name: "b", Prompt: "do b", Output: ys, InputSchemaJSON: `{"type":"object","required":["x"]}`},
	}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, `{"in":0}`, nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	reqs := fr.requests()
	if len(reqs) != 2 || reqs[0].Output == nil || reqs[0].Output.Name != "X" || reqs[1].Output == nil || reqs[1].Output.Name != "Y" || reqs[0].InputJSON != `{"in":0}` || reqs[1].InputJSON != `{"x":1}` {
		t.Fatalf("unexpected requests: %+v", reqs)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `{"y":2}` {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
}

func TestEngine_RetryCarriesReasonsAndStopsAtProgressLimit(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{Reasons: []string{"missing field foo"}}, nil
	}}
	e := New(repo, fr, Options{MaxNoProgress: 3})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", twoSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	reqs := fr.requests()
	if len(reqs) != 3 {
		t.Fatalf("attempts = %d, want 3", len(reqs))
	}
	if strings.Contains(reqs[0].Prompt, "missing field foo") || !strings.Contains(reqs[1].Prompt, "missing field foo") {
		t.Fatalf("prompts: %q / %q", reqs[0].Prompt, reqs[1].Prompt)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunFailed {
		t.Fatalf("status = %s", row.Status)
	}
}

func TestEngine_OutputViolatingSchemaFailsAttempt(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{"x":"not an int"}`}, nil
	}}
	e := New(repo, fr, Options{MaxNoProgress: 5})
	xs := &OutputSchema{JSONSchema: `{"type":"object","required":["x"],"properties":{"x":{"type":"integer"}}}`, Name: "X"}
	def := Definition{Steps: []Step{{Name: "a", Prompt: "p", Output: xs, RetryLimit: 2}}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	// RetryLimit 2 overrides the engine limit of 5.
	if n := len(fr.requests()); n != 2 {
		t.Fatalf("attempts = %d, want 2", n)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunFailed || row.OutputJSON != "" {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
}

func TestEngine_InputViolatingSchemaFailsRun(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: "{}"}, nil
	}}
	e := New(repo, fr, Options{})
	def := Definition{Steps: []Step{{Name: "a", Prompt: "p", InputSchemaJSON: `{"type":"object","required":["need"]}`}}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, `{"other":1}`, nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	if n := len(fr.requests()); n != 0 {
		t.Fatalf("runner called %d times, want 0", n)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunFailed {
		t.Fatalf("status = %s", row.Status)
	}
}

func TestEngine_ProgressResetsCounter(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		if req.Attempt < 5 {
			return StepResult{Reasons: []string{"reason " + string(rune('a'+req.Attempt))}}, nil
		}
		return StepResult{OutputJSON: "{}"}, nil
	}}
	e := New(repo, fr, Options{MaxNoProgress: 2})
	def := Definition{Steps: []Step{{Name: "a", Prompt: "p"}}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunSucceeded {
		t.Fatalf("status = %s", row.Status)
	}
}

func TestEngine_ResumesFromStoredRecords(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	defJSON := `{"steps":[{"name":"a","prompt":"do a"},{"name":"b","prompt":"do b"}]}`
	if err := repo.CreateRun(ctx, testScope, &store.PipelineRunRow{
		ID: "r1", DefinitionJSON: defJSON, InputJSON: `{"in":0}`, OutputJSON: `{"x":1}`,
		Status: store.PipelineRunRunning, CurrentStep: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(ctx, testScope, &store.PipelineStepAttemptRow{
		ID: "r1-s1-a1", RunID: "r1", StepIndex: 1, Attempt: 1, Status: "failed", Reasons: `["bad y"]`,
	}); err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{"y":2}`}, nil
	}}
	e := New(repo, fr, Options{})
	if err := e.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	reqs := fr.requests()
	if len(reqs) != 1 || reqs[0].StepIndex != 1 || reqs[0].InputJSON != `{"x":1}` || reqs[0].Attempt != 2 {
		t.Fatalf("requests: %+v", reqs)
	}
	if !strings.Contains(reqs[0].Prompt, "bad y") {
		t.Fatalf("prompt lacks stored reasons: %q", reqs[0].Prompt)
	}
	row, err := repo.GetRun(ctx, testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `{"y":2}` {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
}

func TestResumeKeepsMetadata(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	// First engine runs step a and blocks in step b; Stop leaves the run unfinished.
	fr1 := &fakeRunner{started: make(chan struct{}, 4), fn: func(ctx context.Context, req StepRequest) (StepResult, error) {
		if req.StepName == "b" {
			<-ctx.Done()
			return StepResult{}, ctx.Err()
		}
		return StepResult{OutputJSON: `{}`}, nil
	}}
	e1 := New(repo, fr1, Options{})
	if err := e1.StartRun(ctx, testScope, "r1", "p", twoSteps(), "", map[string]string{"checkout": "c1"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for len(fr1.requests()) < 2 {
		select {
		case <-deadline:
			t.Fatal("step b never started")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := e1.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	fr2 := &fakeRunner{fn: func(_ context.Context, _ StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{}`}, nil
	}}
	e2 := New(repo, fr2, Options{})
	if err := e2.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e2, "r1")
	reqs := fr2.requests()
	if len(reqs) == 0 {
		t.Fatal("no step ran after resume")
	}
	for _, r := range reqs {
		if r.Metadata["checkout"] != "c1" {
			t.Fatalf("step %q metadata after resume = %v", r.StepName, r.Metadata)
		}
	}
}

func TestResumeRowWithoutMetadataHasEmptyMetadata(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	if err := repo.CreateRun(ctx, testScope, &store.PipelineRunRow{
		ID: "r1", DefinitionJSON: `{"steps":[{"name":"a","prompt":"do a"}]}`, Status: store.PipelineRunRunning,
	}); err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{fn: func(_ context.Context, _ StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{}`}, nil
	}}
	e := New(repo, fr, Options{})
	if err := e.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	reqs := fr.requests()
	if len(reqs) != 1 || len(reqs[0].Metadata) != 0 {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestDecodeMetadataInvalidGivesNil(t *testing.T) {
	if m := DecodeMetadata("r1", "{not json"); m != nil {
		t.Fatalf("got %v", m)
	}
	if m := DecodeMetadata("r1", ""); m != nil {
		t.Fatalf("got %v", m)
	}
}

func TestEngine_CancelStopsInFlightTurn(t *testing.T) {
	repo := newRepo(t)
	canceled := make(chan struct{})
	fr := &fakeRunner{started: make(chan struct{}, 1), fn: func(ctx context.Context, req StepRequest) (StepResult, error) {
		<-ctx.Done()
		close(canceled)
		return StepResult{}, ctx.Err()
	}}
	e := New(repo, fr, Options{})
	ctx := context.Background()
	if err := e.StartRun(ctx, testScope, "r1", "p", twoSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fr.started:
	case <-time.After(10 * time.Second):
		t.Fatal("runner never started")
	}
	if err := e.CancelRun(ctx, testScope, "r1"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-canceled:
	default:
		t.Fatal("runner context was not canceled")
	}
	row, err := repo.GetRun(ctx, testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunCanceled {
		t.Fatalf("status = %s", row.Status)
	}
}

func TestRunStepStopsAtTotalLimitWhenReasonsKeepChanging(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{Reasons: []string{"reason " + strings.Repeat("x", req.Attempt)}}, nil
	}}
	e := New(repo, fr, Options{MaxNoProgress: 2, MaxTotalAttempts: 4})
	def := Definition{Steps: []Step{{Name: "a", Prompt: "p"}}}
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	if n := len(fr.requests()); n != 4 {
		t.Fatalf("attempts = %d, want 4", n)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunFailed {
		t.Fatalf("status = %s", row.Status)
	}
}

func TestEngineConfigErrorNotRetried(t *testing.T) {
	repo := newRepo(t)
	fr := &fakeRunner{fn: func(_ context.Context, _ StepRequest) (StepResult, error) {
		return StepResult{}, &ConfigError{Msg: "agent profile \"ghost\" is not registered"}
	}}
	e := New(repo, fr, Options{MaxNoProgress: 3})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", twoSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	if n := len(fr.requests()); n != 1 {
		t.Fatalf("attempts = %d, want 1", n)
	}
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunFailed {
		t.Fatalf("status = %s", row.Status)
	}
	atts, err := repo.ListAttemptsForStep(context.Background(), testScope, "r1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(atts) != 1 || atts[0].Status != "failed" || !strings.Contains(atts[0].Reasons, "ghost") {
		t.Fatalf("attempts = %+v", atts)
	}

	// A transient error is still retried.
	repo2 := newRepo(t)
	fr2 := &fakeRunner{fn: func(_ context.Context, _ StepRequest) (StepResult, error) {
		return StepResult{}, errors.New("transient")
	}}
	e2 := New(repo2, fr2, Options{MaxNoProgress: 3})
	if err := e2.StartRun(context.Background(), testScope, "r2", "p", twoSteps(), "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e2, "r2")
	if n := len(fr2.requests()); n != 3 {
		t.Fatalf("transient attempts = %d, want 3", n)
	}
}
