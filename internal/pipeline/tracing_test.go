package pipeline

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func hasAttr(s sdktrace.ReadOnlySpan, key string) bool {
	for _, a := range s.Attributes() {
		if string(a.Key) == key {
			return true
		}
	}
	return false
}

// Regression: step attempts never recorded the agent session they ran in, so
// nothing led from an attempt to what the agent did.
func TestAttemptStoresRunnerSessionID(t *testing.T) {
	fr := &fakeRunner{fn: func(_ context.Context, _ StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{"v":1}`, SessionID: "sess-attempt-1"}, nil
	}}
	repo := newRepo(t)
	e := New(repo, fr, Options{MaxNoProgress: 3})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", Definition{Steps: []Step{{Name: "s", Prompt: "go"}}}, "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	atts, err := repo.ListAttempts(context.Background(), testScope, "r1")
	if err != nil || len(atts) != 1 {
		t.Fatalf("attempts = %v, %v", atts, err)
	}
	if atts[0].SessionID != "sess-attempt-1" {
		t.Fatalf("attempt session = %q, want sess-attempt-1", atts[0].SessionID)
	}
}

// Regression: every fan-out child's attempts hung directly off the fan-out
// step span, so an item that needed retries could not be told apart. Each item
// now has its own span holding its attempts, with the attempt count on it.
func TestFanOutItemSpanGroupsItsRetries(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	var tries sync.Map
	fr := &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		n, _ := tries.LoadOrStore(req.InputJSON, new(atomic.Int32))
		if req.InputJSON == "1" && n.(*atomic.Int32).Add(1) == 1 {
			return StepResult{Reasons: []string{"first try fails"}}, nil
		}
		return StepResult{OutputJSON: `{"ok":true}`}, nil
	}}
	def := Definition{Steps: []Step{{
		Name: "fan", Kind: StepKindFanOut,
		FanOut: &FanOut{ListField: "items", Child: &Step{Name: "child", Prompt: "do", RetryLimit: 3}},
	}}}
	runFanOutTest(t, fr, Options{Tracer: tp.Tracer("test")}, def, itemsInput(2))

	spans := rec.Ended()
	byID := map[string]sdktrace.ReadOnlySpan{}
	var step sdktrace.ReadOnlySpan
	for _, s := range spans {
		byID[s.SpanContext().SpanID().String()] = s
		if s.Name() == "pipeline.step" {
			step = s
		}
	}
	item := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range spans {
		if s.Name() == "fan[0]" || s.Name() == "fan[1]" {
			item[s.Name()] = s
			if s.Parent().SpanID() != step.SpanContext().SpanID() {
				t.Fatalf("%s is not under the fan-out step", s.Name())
			}
		}
	}
	attemptsUnder := func(name string) int {
		n := 0
		for _, s := range spans {
			if s.Name() == "pipeline.attempt" && s.Parent().SpanID() == item[name].SpanContext().SpanID() {
				n++
			}
		}
		return n
	}
	if len(item) != 2 || attemptsUnder("fan[0]") != 1 || attemptsUnder("fan[1]") != 2 {
		t.Fatalf("items %v; attempts under fan[0]=%d fan[1]=%d", item, attemptsUnder("fan[0]"), attemptsUnder("fan[1]"))
	}
	for _, a := range item["fan[1]"].Attributes() {
		if a.Key == "pipeline.attempts" && a.Value.AsInt64() != 2 {
			t.Fatalf("fan[1] pipeline.attempts = %d, want 2", a.Value.AsInt64())
		}
	}
}

// Regression: a run started from a host request began a trace of its own, so
// the host's review and its two pipeline runs were three unrelated traces.
func TestRunSpanContinuesTheStartersTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	repo := newRepo(t)
	e := New(repo, echoRunner(), Options{MaxNoProgress: 3, Tracer: tp.Tracer("test")})
	ctx, starter := tp.Tracer("test").Start(context.Background(), "host.review")
	if err := e.StartRun(ctx, testScope, "r1", "p", Definition{Steps: []Step{{Name: "s", Prompt: "go"}}}, "", nil); err != nil {
		t.Fatal(err)
	}
	starter.End()
	waitRun(t, e, "r1")
	for _, s := range rec.Ended() {
		if s.Name() == "pipeline.run" {
			if s.Parent().SpanID() != starter.SpanContext().SpanID() {
				t.Fatalf("pipeline.run parent = %v, want the starter span", s.Parent())
			}
			return
		}
	}
	t.Fatal("no pipeline.run span")
}

// A run records nested spans: pipeline.run > pipeline.step > pipeline.attempt
// > pipeline.judge, so a trace viewer shows what each run did.
func TestEngineRecordsRunStepAttemptAndJudgeSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	reg := NewRegistry()
	if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, "j", HookFunc(func(context.Context, *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
		return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_ACCEPT}, nil
	})); err != nil {
		t.Fatal(err)
	}
	repo := newRepo(t)
	e := New(repo, echoRunner(), Options{MaxNoProgress: 3, Hooks: reg, Tracer: tp.Tracer("test")})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", judgeStep("j", 0), "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")

	byName := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		byName[s.Name()] = s
	}
	if in := byName["pipeline.attempt"]; !hasAttr(in, "pipeline.input") {
		t.Fatalf("attempt span has no pipeline.input: %v", in.Attributes())
	}
	chain := []string{"pipeline.run", "pipeline.step", "pipeline.attempt", "pipeline.judge"}
	for i, name := range chain {
		s, ok := byName[name]
		if !ok {
			t.Fatalf("no %s span; got %v", name, rec.Ended())
		}
		if i > 0 && s.Parent().SpanID() != byName[chain[i-1]].SpanContext().SpanID() {
			t.Fatalf("%s is not a child of %s", name, chain[i-1])
		}
	}
}
