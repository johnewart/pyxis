package llmdhost

import (
	"context"
	"errors"
	"fmt"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/pipeline"
)

// Judge decides on a pipeline step's output. It takes and returns only proto
// messages, so the same judge could later sit behind a gRPC hook stream. A
// returned error, or exceeding the step's judge deadline, fails the attempt
// with a reason.
type Judge interface {
	Call(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error)
}

// JudgeFunc adapts a function to Judge.
type JudgeFunc func(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error)

// Call calls f.
func (f JudgeFunc) Call(ctx context.Context, req *llmv1.HookRequest) (*llmv1.HookVerdict, error) {
	return f(ctx, req)
}

// RegisterJudge registers an in-process judge under name in the pipeline
// registry; pipeline judge steps name it. It replaces any judge of that name.
func (h *Host) RegisterJudge(name string, j Judge) error {
	if h == nil || h.judges == nil {
		return errors.New("register judge: host is not initialized")
	}
	if j == nil {
		return fmt.Errorf("register judge %q: judge is nil", name)
	}
	return h.judges.Register(llmv1.HookKind_HOOK_KIND_JUDGE, name, pipeline.HookFunc(j.Call))
}

// UnregisterJudge removes the judge registered under name, if any.
func (h *Host) UnregisterJudge(name string) {
	if h == nil || h.judges == nil {
		return
	}
	h.judges.Unregister(llmv1.HookKind_HOOK_KIND_JUDGE, name)
}
