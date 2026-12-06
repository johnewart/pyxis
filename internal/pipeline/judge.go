package pipeline

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
)

// StepKindJudge is the Step.Kind of a judge step.
const StepKindJudge = "judge"

// DefaultJudgeTimeout bounds one judge call when Step.JudgeTimeoutMS is 0.
const DefaultJudgeTimeout = 30 * time.Second

// judge calls the step's judge on output. It returns the (possibly filtered)
// output, or failure reasons. Every failure mode is an ordinary reason.
func (e *Engine) judge(ctx context.Context, sc serverutil.Scope, runID string, stepIndex, attempt int, step Step, output string) (string, []string) {
	start := time.Now()
	ctx, span := e.tracer.Start(ctx, "pipeline.judge", trace.WithAttributes(
		attribute.String("pipeline.run_id", runID),
		attribute.String("pipeline.judge", step.Judge),
		attribute.String("pipeline.story", step.Story),
		attribute.Int("pipeline.attempt", attempt),
		attribute.Int("pipeline.input_bytes", len(output)),
	))
	defer span.End()
	out, reasons, outcome := e.callJudge(ctx, sc, runID, stepIndex, attempt, step, output)
	span.SetAttributes(attribute.String("pipeline.judge_outcome", outcome), attribute.Int("pipeline.output_bytes", len(out)))
	if len(reasons) > 0 {
		span.SetAttributes(attribute.StringSlice("pipeline.failure_reasons", reasons))
		span.SetStatus(codes.Error, strings.Join(reasons, "; "))
	}
	e.metrics.JudgeCall(outcome, time.Since(start))
	return out, reasons
}

func (e *Engine) callJudge(ctx context.Context, sc serverutil.Scope, runID string, stepIndex, attempt int, step Step, output string) (string, []string, string) {
	h, ok := e.hooks.Lookup(llmv1.HookKind_HOOK_KIND_JUDGE, step.Judge)
	if !ok {
		return "", []string{fmt.Sprintf("judge %q is not registered", step.Judge)}, "missing"
	}
	timeout := DefaultJudgeTimeout
	if step.JudgeTimeoutMS > 0 {
		timeout = time.Duration(step.JudgeTimeoutMS) * time.Millisecond
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req := &llmv1.HookRequest{
		Kind: llmv1.HookKind_HOOK_KIND_JUDGE, RunId: runID,
		StepId: fmt.Sprintf("%s-s%d", runID, stepIndex), Name: step.Judge,
		InputJson: []byte(output), Attempt: int32(attempt),
		Scope: &llmv1.HookScope{
			TenantId: sc.TenantID, ScopeId: sc.ScopeID, PrincipalId: sc.PrincipalID,
		},
		Story: step.Story,
	}
	type result struct {
		v   *llmv1.HookVerdict
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("judge panicked: %v", r)}
			}
		}()
		v, err := h.Call(cctx, req)
		ch <- result{v, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-cctx.Done():
		if ctx.Err() != nil {
			return "", []string{"judge call canceled"}, "canceled"
		}
		log.Printf("pipeline: run %s: judge %q timed out after %s", runID, step.Judge, timeout)
		return "", []string{fmt.Sprintf("judge %q timed out after %s", step.Judge, timeout)}, "timeout"
	}
	if res.err != nil {
		log.Printf("pipeline: run %s: judge %q: %v", runID, step.Judge, res.err)
		return "", []string{fmt.Sprintf("judge %q failed: %v", step.Judge, res.err)}, "error"
	}
	if res.v == nil {
		return "", []string{fmt.Sprintf("judge %q returned no verdict", step.Judge)}, "error"
	}
	switch res.v.GetVerdict() {
	case llmv1.HookVerdictKind_HOOK_VERDICT_KIND_ACCEPT:
		return output, nil, "accept"
	case llmv1.HookVerdictKind_HOOK_VERDICT_KIND_FILTER:
		return string(res.v.GetOutputJson()), nil, "filter"
	case llmv1.HookVerdictKind_HOOK_VERDICT_KIND_REJECT:
		rs := res.v.GetReasons()
		if len(rs) == 0 {
			rs = []string{fmt.Sprintf("judge %q rejected the output", step.Judge)}
		}
		return "", rs, "reject"
	default:
		return "", []string{fmt.Sprintf("judge %q returned an unknown verdict %s", step.Judge, strings.ToLower(res.v.GetVerdict().String()))}, "error"
	}
}
