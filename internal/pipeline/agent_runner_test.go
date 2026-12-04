package pipeline

import (
	"context"
	"errors"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/grpc"
)

type scopeProbeLLM struct {
	sid   string
	scope serverutil.Scope
	scErr error
}

func (f *scopeProbeLLM) ChatStream(req *llmv1.ChatStreamRequest, stream grpc.ServerStreamingServer[llmv1.ConversationStreamFrame]) error {
	f.sid = req.GetSessionId()
	f.scope, f.scErr = serverutil.ScopeFromContext(stream.Context())
	return errors.New("probe done")
}
func (f *scopeProbeLLM) CancelTurn(context.Context, *llmv1.CancelTurnRequest) (*llmv1.CancelTurnResponse, error) {
	return &llmv1.CancelTurnResponse{}, nil
}
func (f *scopeProbeLLM) GetSessionHistory(context.Context, *llmv1.GetSessionHistoryRequest) (*llmv1.GetSessionHistoryResponse, error) {
	return &llmv1.GetSessionHistoryResponse{}, nil
}
func (f *scopeProbeLLM) GenerateOnce(context.Context, *llmv1.GenerateOnceRequest) (*llmv1.AssistantReply, error) {
	return &llmv1.AssistantReply{}, nil
}
func (f *scopeProbeLLM) DestroySession(context.Context, *llmv1.DestroySessionRequest) (*llmv1.DestroySessionResponse, error) {
	return &llmv1.DestroySessionResponse{}, nil
}

type recordEnsurer struct {
	reqs  []*llmv1.EnsureSessionRequest
	scope serverutil.Scope
}

func (r *recordEnsurer) EnsureSession(ctx context.Context, req *llmv1.EnsureSessionRequest) (*llmv1.EnsureSessionResponse, error) {
	r.reqs = append(r.reqs, req)
	r.scope, _ = serverutil.ScopeFromContext(ctx)
	return &llmv1.EnsureSessionResponse{}, nil
}

func TestAgentRunnerEnsuresSessionAndCarriesScope(t *testing.T) {
	llm := &scopeProbeLLM{}
	ens := &recordEnsurer{}
	a := &AgentRunner{LLM: llm, Sessions: ens}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "build", Prompt: "hi"})
	if len(ens.reqs) != 1 || ens.reqs[0].GetSessionId() == "" {
		t.Fatalf("ensure calls = %v", ens.reqs)
	}
	if llm.sid != ens.reqs[0].GetSessionId() {
		t.Fatalf("chat session %q != ensured %q", llm.sid, ens.reqs[0].GetSessionId())
	}
	if ens.reqs[0].GetChatSurface() != "build" {
		t.Fatalf("profile = %q", ens.reqs[0].GetChatSurface())
	}
	if llm.scErr != nil || llm.scope.TenantID != "t1" || llm.scope.ScopeID != "s1" || ens.scope.TenantID != "t1" {
		t.Fatalf("scope = %+v err=%v ensure scope=%+v", llm.scope, llm.scErr, ens.scope)
	}
}
