package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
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

type recordProfileSessions struct {
	recordEnsurer
	profReqs  []*llmv1.CreateSessionFromAgentProfileRequest
	profScope serverutil.Scope
	profErr   error
}

func (r *recordProfileSessions) CreateSessionFromAgentProfile(ctx context.Context, req *llmv1.CreateSessionFromAgentProfileRequest) (*llmv1.CreateSessionFromAgentProfileResponse, error) {
	r.profReqs = append(r.profReqs, req)
	r.profScope, _ = serverutil.ScopeFromContext(ctx)
	if r.profErr != nil {
		return nil, r.profErr
	}
	return &llmv1.CreateSessionFromAgentProfileResponse{}, nil
}

func TestAgentRunnerProfileErrors(t *testing.T) {
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	req := StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "reviewer", Story: "S-9", Prompt: "hi"}

	sess := &recordProfileSessions{profErr: status.Error(codes.NotFound, "no profile")}
	a := &AgentRunner{LLM: &scopeProbeLLM{}, Sessions: sess}
	_, err := a.RunStep(context.Background(), req)
	var ce *ConfigError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), `"reviewer"`) {
		t.Fatalf("err = %v", err)
	}
	if len(sess.reqs) != 0 {
		t.Fatalf("ensure calls = %d", len(sess.reqs))
	}

	sess = &recordProfileSessions{profErr: status.Error(codes.Internal, "boom")}
	a = &AgentRunner{LLM: &scopeProbeLLM{}, Sessions: sess}
	if _, err := a.RunStep(context.Background(), req); err == nil {
		t.Fatal("expected error")
	}
	if len(sess.reqs) != 0 {
		t.Fatalf("ensure calls = %d", len(sess.reqs))
	}
}

func TestAgentRunnerUnknownProfileFails(t *testing.T) {
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	sess := &recordProfileSessions{profErr: status.Error(codes.NotFound, "no profile")}
	a := &AgentRunner{LLM: &scopeProbeLLM{}, Sessions: sess}
	_, err := a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "ghost", Prompt: "hi"})
	var ce *ConfigError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), `"ghost"`) {
		t.Fatalf("err = %v", err)
	}
	if len(sess.reqs) != 0 {
		t.Fatalf("ensure calls = %d", len(sess.reqs))
	}
	// No profile: EnsureSession is used.
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r2", Scope: sc, StepName: "x", Attempt: 1, Prompt: "hi"})
	if len(sess.reqs) != 1 {
		t.Fatalf("ensure calls = %d, want 1", len(sess.reqs))
	}
}

func TestAgentRunnerResolvesProfileAndCarriesStory(t *testing.T) {
	llm := &scopeProbeLLM{}
	sess := &recordProfileSessions{}
	a := &AgentRunner{LLM: llm, Sessions: sess}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "reviewer", Story: "S-9", Prompt: "hi"})
	if len(sess.reqs) != 0 || len(sess.profReqs) != 1 {
		t.Fatalf("ensure=%d profile=%d", len(sess.reqs), len(sess.profReqs))
	}
	r := sess.profReqs[0]
	if r.GetAgentProfileId() != "reviewer" || r.GetSessionId() == "" || r.GetSessionId() != llm.sid {
		t.Fatalf("profile req = %v chat sid %q", r, llm.sid)
	}
	if r.GetToolContext()["story"] != "S-9" {
		t.Fatalf("tool_context = %v", r.GetToolContext())
	}
	if sess.profScope.TenantID != "t1" || sess.profScope.ScopeID != "s1" || llm.scope.TenantID != "t1" || llm.scope.ScopeID != "s1" {
		t.Fatalf("scope profile=%+v chat=%+v", sess.profScope, llm.scope)
	}
	sess.profReqs = nil
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r2", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "reviewer", Prompt: "hi"})
	if len(sess.profReqs) != 1 {
		t.Fatalf("profile calls = %d", len(sess.profReqs))
	}
	if _, ok := sess.profReqs[0].GetToolContext()["story"]; ok {
		t.Fatalf("story key present without story")
	}
}

func TestAgentRunnerPassesProviderAndModelOverrides(t *testing.T) {
	sess := &recordProfileSessions{}
	a := &AgentRunner{LLM: &scopeProbeLLM{}, Sessions: sess}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "reviewer", ProviderID: "prov", Model: "big", Prompt: "hi"})
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r2", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "reviewer", Prompt: "hi"})
	if len(sess.profReqs) != 2 {
		t.Fatalf("profile calls = %d", len(sess.profReqs))
	}
	r := sess.profReqs[0]
	if r.LlmProviderIdOverride == nil || r.GetLlmProviderIdOverride() != "prov" || r.DefaultModelOverride == nil || r.GetDefaultModelOverride() != "big" {
		t.Fatalf("overrides = %v / %v", r.LlmProviderIdOverride, r.DefaultModelOverride)
	}
	if r := sess.profReqs[1]; r.LlmProviderIdOverride != nil || r.DefaultModelOverride != nil {
		t.Fatalf("unexpected overrides without fields: %v / %v", r.LlmProviderIdOverride, r.DefaultModelOverride)
	}
}

func TestAgentRunnerToolContextCarriesMetadataAndStoryWins(t *testing.T) {
	ens := &recordEnsurer{}
	a := &AgentRunner{LLM: &scopeProbeLLM{}, Sessions: ens}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	md := map[string]string{"checkout": "c1", "story": "from-metadata"}
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, Story: "S-1", Prompt: "hi", Metadata: md})
	tc := ens.reqs[0].GetToolContext()
	if len(tc) != 2 || tc["checkout"] != "c1" || tc["story"] != "S-1" {
		t.Fatalf("tool context = %v", tc)
	}
	if md["story"] != "from-metadata" {
		t.Fatalf("metadata map was mutated: %v", md)
	}
	// Metadata alone, no story.
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r2", Scope: sc, StepName: "x", Attempt: 1, Prompt: "hi", Metadata: map[string]string{"checkout": "c2"}})
	tc = ens.reqs[1].GetToolContext()
	if len(tc) != 1 || tc["checkout"] != "c2" {
		t.Fatalf("tool context = %v", tc)
	}
}

func TestAgentRunnerEnsuresSessionAndCarriesScope(t *testing.T) {
	llm := &scopeProbeLLM{}
	ens := &recordEnsurer{}
	a := &AgentRunner{LLM: llm, Sessions: ens}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}
	_, _ = a.RunStep(context.Background(), StepRequest{RunID: "r1", Scope: sc, StepName: "x", Attempt: 1, AgentProfile: "build", Story: "S-1", Prompt: "hi"})
	if len(ens.reqs) != 1 || ens.reqs[0].GetSessionId() == "" {
		t.Fatalf("ensure calls = %v", ens.reqs)
	}
	if llm.sid != ens.reqs[0].GetSessionId() {
		t.Fatalf("chat session %q != ensured %q", llm.sid, ens.reqs[0].GetSessionId())
	}
	if ens.reqs[0].GetToolContext()["story"] != "S-1" {
		t.Fatalf("tool context = %v", ens.reqs[0].GetToolContext())
	}
	if llm.scErr != nil || llm.scope.TenantID != "t1" || llm.scope.ScopeID != "s1" || ens.scope.TenantID != "t1" {
		t.Fatalf("scope = %+v err=%v ensure scope=%+v", llm.scope, llm.scErr, ens.scope)
	}
}
