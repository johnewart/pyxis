package pipeline

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/store"
)

func judgeStep(name string, timeoutMS int) Definition {
	return Definition{Steps: []Step{{Name: "j", Prompt: "write", Kind: StepKindJudge, Judge: name, JudgeTimeoutMS: timeoutMS}}}
}

func echoRunner() *fakeRunner {
	return &fakeRunner{fn: func(_ context.Context, req StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `{"v":1}`}, nil
	}}
}

func runJudge(t *testing.T, fr *fakeRunner, reg *Registry, def Definition) *store.PipelineRunRow {
	t.Helper()
	repo := newRepo(t)
	e := New(repo, fr, Options{MaxNoProgress: 3, Hooks: reg})
	if err := e.StartRun(context.Background(), testScope, "r1", "p", def, "", nil); err != nil {
		t.Fatal(err)
	}
	waitRun(t, e, "r1")
	row, err := repo.GetRun(context.Background(), testScope, "r1")
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func TestJudgeFilterAndRejectFeedsRetry(t *testing.T) {
	reg := NewRegistry()
	var calls atomic.Int32
	if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, "j", HookFunc(func(_ context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
		if calls.Add(1) == 1 {
			return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_REJECT, Reasons: []string{"too vague"}}, nil
		}
		return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_FILTER, OutputJson: []byte(`{"filtered":true}`)}, nil
	})); err != nil {
		t.Fatal(err)
	}
	fr := echoRunner()
	row := runJudge(t, fr, reg, judgeStep("j", 0))
	reqs := fr.requests()
	if len(reqs) != 2 || strings.Contains(reqs[0].Prompt, "too vague") || !strings.Contains(reqs[1].Prompt, "too vague") {
		t.Fatalf("reasons not fed to retry: %+v", reqs)
	}
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `{"filtered":true}` {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
}

func TestHookMessagesAreProtoAndEngineUsesRegistry(t *testing.T) {
	reg := NewRegistry()
	var got *llmv1.HookRequest
	if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, "named", HookFunc(func(_ context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
		got = req
		return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_ACCEPT}, nil
	})); err != nil {
		t.Fatal(err)
	}
	row := runJudge(t, echoRunner(), reg, judgeStep("named", 0))
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `{"v":1}` {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
	if got == nil || got.Kind != llmv1.HookKind_HOOK_KIND_JUDGE || got.Name != "named" || got.RunId != "r1" || got.Attempt != 1 || string(got.InputJson) != `{"v":1}` {
		t.Fatalf("request = %v", got)
	}
}

// Regression: a judge had no way to know the run's workspace or story, so
// owlbert's review judge looked chapters up in the wrong workspace and failed
// every manuscript review with "no story key for the review run".
func TestJudgeRequestCarriesRunScopeAndStepStory(t *testing.T) {
	reg := NewRegistry()
	var got *llmv1.HookRequest
	if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, "scoped", HookFunc(func(_ context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
		got = req
		return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_ACCEPT}, nil
	})); err != nil {
		t.Fatal(err)
	}
	def := judgeStep("scoped", 0)
	def.Steps[0].Story = "story-1"
	runJudge(t, echoRunner(), reg, def)
	if got == nil {
		t.Fatal("judge not called")
	}
	if got.GetStory() != "story-1" {
		t.Fatalf("story = %q, want story-1", got.GetStory())
	}
	if got.GetScope().GetTenantId() != testScope.TenantID || got.GetScope().GetScopeId() != testScope.ScopeID {
		t.Fatalf("scope = %v, want %+v", got.GetScope(), testScope)
	}
}

func TestJudgeTimeoutAndMissingFailAttempt(t *testing.T) {
	reg := NewRegistry()
	for name, h := range map[string]Hook{
		"slow": HookFunc(func(ctx context.Context, _ *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}),
		"broken": HookFunc(func(context.Context, *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
			return nil, errors.New("disconnected")
		}),
	} {
		if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, name, h); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{"slow": "timed out", "broken": "disconnected", "nope": "not registered"} {
		fr := echoRunner()
		start := time.Now()
		row := runJudge(t, fr, reg, judgeStep(name, 20))
		if row.Status != store.PipelineRunFailed || !strings.Contains(row.FailureReason, want) {
			t.Fatalf("%s: run = %s %q", name, row.Status, row.FailureReason)
		}
		if n := len(fr.requests()); n != 3 {
			t.Fatalf("%s: attempts = %d, want 3", name, n)
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("%s: took too long", name)
		}
	}
}

// remoteJudge only exchanges proto messages, like a gRPC hook stream would.
type remoteJudge struct{}

func (remoteJudge) Call(_ context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
	out := []byte(strings.ToUpper(string(req.GetInputJson())))
	return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_FILTER, OutputJson: out}, nil
}

func TestFakeNonInProcessJudgeThroughRegistry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(llmv1.HookKind_HOOK_KIND_JUDGE, "remote", remoteJudge{}); err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{fn: func(context.Context, StepRequest) (StepResult, error) {
		return StepResult{OutputJSON: `"abc"`}, nil
	}}
	row := runJudge(t, fr, reg, judgeStep("remote", 0))
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `"ABC"` {
		t.Fatalf("run = %s %q", row.Status, row.OutputJSON)
	}
}
