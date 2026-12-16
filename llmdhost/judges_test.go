package llmdhost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/pipeline"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
)

type noopRunner struct{}

func (noopRunner) RunStep(context.Context, pipeline.StepRequest) (pipeline.StepResult, error) {
	return pipeline.StepResult{OutputJSON: `{"v":1}`}, nil
}

func TestRegisteredJudgeWorksInRun(t *testing.T) {
	dir := t.TempDir()
	h, err := New(Config{
		DatabaseDSN:         filepath.Join(dir, "llmd.sqlite"),
		KnowledgeSQLitePath: filepath.Join(dir, "knowledge.sqlite"),
		RuntimeIdleEvict:    -1,
		PipelineRunner:      noopRunner{},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if err := h.RegisterJudge("filter", JudgeFunc(func(_ context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
		return &llmv1.HookVerdict{Verdict: llmv1.HookVerdictKind_HOOK_VERDICT_KIND_FILTER, OutputJson: []byte(`{"filtered":true}`)}, nil
	})); err != nil {
		t.Fatalf("RegisterJudge: %v", err)
	}
	sc := serverutil.Scope{TenantID: "t1"}
	def := pipeline.Definition{Steps: []pipeline.Step{{Name: "j", Prompt: "make it", Kind: pipeline.StepKindJudge, Judge: "filter"}}}
	if err := h.pipelines.StartRun(context.Background(), sc, "r1", "p", def, "", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.pipelines.Wait(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	row, err := h.pipelineRepo.GetRun(context.Background(), sc, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != store.PipelineRunSucceeded || row.OutputJSON != `{"filtered":true}` {
		t.Fatalf("run = %s %q (%s)", row.Status, row.OutputJSON, row.FailureReason)
	}
}
