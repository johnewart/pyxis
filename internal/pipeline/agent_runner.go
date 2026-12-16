package pipeline

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/pipeline/runner"
)

// AgentRunner adapts the story 2 agent runner (runner.RunTurn) to StepRunner.
// Each step is one agent turn; the turn's typed TurnResult becomes the
// StepResult: a JSON outcome is the output, validation or submission failures
// become Reasons (so the engine retries), and transport errors are returned.
type AgentRunner struct {
	LLM runner.LLM
	// Sessions creates the step's session (in the run's scope) before the turn.
	Sessions SessionEnsurer
	// Spec returns the typed result spec for a step; nil means no ResultSpec.
	Spec func(req StepRequest) *llmv1.ResultSpec
}

// SessionEnsurer creates a session; *server.LlmServer implements it.
type SessionEnsurer interface {
	EnsureSession(ctx context.Context, req *llmv1.EnsureSessionRequest) (*llmv1.EnsureSessionResponse, error)
}

// ProfileSessionCreator creates a session from an agent profile;
// *server.LlmServer implements it.
type ProfileSessionCreator interface {
	CreateSessionFromAgentProfile(ctx context.Context, req *llmv1.CreateSessionFromAgentProfileRequest) (*llmv1.CreateSessionFromAgentProfileResponse, error)
}

var _ StepRunner = (*AgentRunner)(nil)

// ConfigError is a configuration failure (unknown profile, unknown provider,
// no provider) that retrying cannot fix; the engine fails the step once.
type ConfigError struct {
	Msg string
}

func (e *ConfigError) Error() string { return e.Msg }

// RunStep implements StepRunner.
func (a *AgentRunner) RunStep(ctx context.Context, req StepRequest) (StepResult, error) {
	if a == nil || a.LLM == nil {
		return StepResult{}, errors.New("agent runner: no LLM configured")
	}
	// Each attempt gets its own session so fan-out children and retries never
	// share a session or run concurrent turns on one.
	sid := req.SessionID
	if sid == "" {
		sid = fmt.Sprintf("pipeline-%s-s%d-%s-a%d", req.RunID, req.StepIndex, req.StepName, req.Attempt)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("llmd.session.id", sid))
	// The in-process ChatStream reads the scope from incoming metadata.
	ctx = req.Scope.IncomingContext(ctx)
	if a.Sessions != nil {
		var toolCtx map[string]string
		if len(req.Metadata) > 0 || req.Story != "" {
			toolCtx = make(map[string]string, len(req.Metadata)+1)
			for k, v := range req.Metadata {
				toolCtx[k] = v
			}
			if req.Story != "" {
				toolCtx["story"] = req.Story
			}
		}
		pc, ok := a.Sessions.(ProfileSessionCreator)
		created := false
		if ok && req.AgentProfile != "" {
			pr := &llmv1.CreateSessionFromAgentProfileRequest{
				AgentProfileId: req.AgentProfile,
				SessionId:      sid,
				ChatSurface:    &req.AgentProfile,
				ToolContext:    toolCtx,
			}
			if req.ProviderID != "" {
				pr.LlmProviderIdOverride = &req.ProviderID
			}
			if req.Model != "" {
				pr.DefaultModelOverride = &req.Model
			}
			_, err := pc.CreateSessionFromAgentProfile(ctx, pr)
			switch {
			case err == nil:
				created = true
			case status.Code(err) == codes.NotFound:
				return StepResult{}, &ConfigError{Msg: fmt.Sprintf("agent profile %q is not registered", req.AgentProfile)}
			case status.Code(err) == codes.FailedPrecondition:
				return StepResult{}, &ConfigError{Msg: status.Convert(err).Message()}
			default:
				return StepResult{}, fmt.Errorf("agent runner: step %q: create session from profile %q: %w", req.StepName, req.AgentProfile, err)
			}
		}
		if !created {
			ens := &llmv1.EnsureSessionRequest{SessionId: sid, ToolContext: toolCtx}
			if req.AgentProfile != "" {
				ens.ChatSurface = &req.AgentProfile
			}
			if _, err := a.Sessions.EnsureSession(ctx, ens); err != nil {
				if status.Code(err) == codes.NotFound {
					return StepResult{}, &ConfigError{Msg: fmt.Sprintf("step %q: %s", req.StepName, status.Convert(err).Message())}
				}
				return StepResult{}, fmt.Errorf("agent runner: step %q: ensure session: %w", req.StepName, err)
			}
		}
	}
	chat := &llmv1.ChatStreamRequest{
		Messages:  []*llmv1.Message{{Role: "user", Content: req.Prompt}},
		SessionId: &sid,
	}
	var spec *llmv1.ResultSpec
	if a.Spec != nil {
		spec = a.Spec(req)
	}
	if spec == nil && req.Output != nil && req.Output.JSONSchema != "" {
		spec = &llmv1.ResultSpec{
			JsonSchema:     req.Output.JSONSchema,
			Name:           req.Output.Name,
			MaxCorrections: int32(req.Output.MaxCorrections),
		}
	}
	res, err := runner.RunTurn(ctx, a.LLM, chat, spec, nil)
	if err != nil {
		return StepResult{}, fmt.Errorf("agent runner: step %q: %w", req.StepName, err)
	}
	if res == nil {
		return StepResult{}, fmt.Errorf("agent runner: step %q: turn returned no typed result", req.StepName)
	}
	if _, ok := res.GetOutcome().(*llmv1.TurnResult_Json); ok {
		return StepResult{OutputJSON: res.GetJson(), SessionID: sid}, nil
	}
	if res.GetFailure() == llmv1.TurnResultFailure_TURN_RESULT_FAILURE_CANCELED {
		return StepResult{}, fmt.Errorf("agent runner: step %q: turn canceled", req.StepName)
	}
	reasons := append([]string(nil), res.GetLastErrors().GetErrors()...)
	if len(reasons) == 0 {
		reasons = []string{"typed result failure: " + res.GetFailure().String()}
	}
	return StepResult{Reasons: reasons, SessionID: sid}, nil
}
