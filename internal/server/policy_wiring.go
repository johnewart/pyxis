package server

import (
	"context"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	conversationevents "github.com/johnewart/pyxis/internal/assistant/conversationevents"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/toolsurface"
	"github.com/johnewart/pyxis/llmdlog"
	"github.com/johnewart/pyxis/policyhook"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// policyRound carries what executeToolForStream needs to call CheckToolCall
// for one agent-loop round.
type policyRound struct {
	round        uint32
	allowed      map[string]bool // nil means FilterTools removed nothing
	providerID   string
	providerType string
	model        string
	messages     []*llmv1.Message
}

type policyRoundKey struct{}

func withPolicyRound(ctx context.Context, pr *policyRound) context.Context {
	return context.WithValue(ctx, policyRoundKey{}, pr)
}

func policyRoundFrom(ctx context.Context) *policyRound {
	pr, _ := ctx.Value(policyRoundKey{}).(*policyRound)
	return pr
}

// policyGuard wraps the configured hooks; nil hooks mean no-op.
func (s *LlmServer) policyGuard() *policyhook.Guard {
	// A host-built Guard already carries the configured fail mode and metrics.
	if g, ok := s.PolicyHooks.(*policyhook.Guard); ok && g != nil {
		return g
	}
	return policyhook.NewGuard(s.PolicyHooks, policyhook.FailClosed, nil, s.Tracer)
}

func policyScopeOf(sc serverutil.Scope) *llmv1.PolicyScope {
	// PrincipalID travels too: a hook that resolves entitlements per person
	// cannot do anything with a tenant alone, and dropping it here made every
	// such hook refuse with "no principal" for reasons invisible at the call
	// site. Empty stays empty — the hook decides what that means.
	return &llmv1.PolicyScope{TenantId: sc.TenantID, WorkspaceId: sc.ScopeID, PrincipalId: sc.PrincipalID}
}

// policyCheckPolicy resolves the effective check policy for a hook.
func (s *LlmServer) policyCheckPolicy(ctx context.Context, pick func(policyhook.HookPolicies) *policyhook.CheckPolicy) *policyhook.CheckPolicy {
	hp, err := s.PolicyHooks.GetCheckPolicy(ctx)
	if err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn, "policy: GetCheckPolicy failed, using default: %v", err)
		if s.DefaultCheckPolicy != nil {
			return s.DefaultCheckPolicy
		}
		return policyhook.DefaultCheckPolicy()
	}
	return policyhook.Resolve(s.DefaultCheckPolicy, pick(hp), nil)
}

/*
 * policyCheckLLM runs CheckLLMCall when the cadence selects this round. It
 * returns the denial reason, the hook's authored message for the person, and
 * true on DENY.
 *
 * THE AUTHORED MESSAGE TRAVELS. This kept only v.Reason -- a short
 * machine-readable token for metrics -- and dropped v.UserMessage on the
 * floor, so a hook that had written an explanation for the requester had
 * nowhere to put it and the turn ended as a bare transport error. A policy
 * that refuses a request for a REASON A PERSON COULD ACT ON (this integration
 * exists for collections, you asked for litigation discovery) is useless if
 * the person is shown an error code instead of the sentence.
 *
 * The two are kept apart rather than merged: Reason stays the stable token
 * that metrics and logs group by, UserMessage is prose that may be rewritten
 * at any time. A caller that has no way to show prose uses the reason alone,
 * which is what applyCompletePolicy does.
 */
func (s *LlmServer) policyCheckLLM(ctx context.Context, req policyhook.LLMCallRequest) (reason, userMessage string, deny bool) {
	if s.PolicyHooks == nil {
		return "", "", false
	}
	cp := s.policyCheckPolicy(ctx, func(h policyhook.HookPolicies) *policyhook.CheckPolicy { return h.LLMCall })
	if !cp.ShouldCheck(req.Round) {
		return "", "", false
	}
	// The request itself, as on the tool-call path: a hook deciding whether
	// this turn may run at all has to see what was asked, and a window is a
	// size, not a filter on role (see withLatestUserMessage).
	req.Messages = withLatestUserMessage(cp.SelectMessages(req.Messages), req.Messages)
	v, _ := s.policyGuard().CheckLLMCall(ctx, req)
	if v.Decision != policyhook.DecisionDeny {
		return "", "", false
	}
	reason = strings.TrimSpace(v.Reason)
	if reason == "" {
		reason = "denied by policy"
	}
	return reason, strings.TrimSpace(v.UserMessage), true
}

// policyFilterTools returns the tools FilterTools allows plus the allowed name
// set. With no hook configured it returns tools unchanged and a nil set.
// prev is the allowed set from the last round in this turn where the filter
// ran (nil if none). On a round the cadence skips, prev is applied again so
// the hook's decision holds until it runs next.
func (s *LlmServer) policyFilterTools(ctx context.Context, req policyhook.FilterToolsRequest, prev map[string]bool) ([]*llmv1.ToolDefinition, map[string]bool) {
	if s.PolicyHooks == nil || len(req.Tools) == 0 {
		return req.Tools, prev
	}
	cp := s.policyCheckPolicy(ctx, func(h policyhook.HookPolicies) *policyhook.CheckPolicy { return h.FilterTools })
	if !cp.ShouldCheck(req.Round) {
		if prev == nil {
			return req.Tools, nil
		}
		return keepAllowedTools(req.Tools, prev), prev
	}
	all := req.Tools
	req.Messages = cp.SelectMessages(req.Messages)
	res, _ := s.policyGuard().FilterTools(ctx, req)
	allowed := make(map[string]bool, len(res.AllowedToolNames))
	for _, n := range res.AllowedToolNames {
		allowed[n] = true
	}
	if res.Decision == policyhook.DecisionDeny {
		allowed = map[string]bool{}
	}
	return keepAllowedTools(all, allowed), allowed
}

func keepAllowedTools(all []*llmv1.ToolDefinition, allowed map[string]bool) []*llmv1.ToolDefinition {
	kept := make([]*llmv1.ToolDefinition, 0, len(all))
	for _, d := range all {
		if allowed[d.GetName()] {
			kept = append(kept, d)
		}
	}
	return kept
}

// applyCompletePolicy applies CheckLLMCall and FilterTools to a prepared
// Complete/CompleteStream call. It returns a gRPC error on DENY.
func (s *LlmServer) applyCompletePolicy(ctx context.Context, p *preparedComplete) error {
	if s.PolicyHooks == nil {
		return nil
	}
	model := p.opt.GetModel()
	scope := policyScopeOf(p.sc)
	// Complete is a single request/response with no conversation stream to
	// put prose on, so the authored message rides the error when there is
	// one: better in the status than discarded.
	if reason, userMessage, deny := s.policyCheckLLM(ctx, policyhook.LLMCallRequest{
		Scope: scope, ProviderID: p.providerID, ProviderType: p.provider.String(), Model: model,
		Purpose: llmv1.PolicyPurpose_POLICY_PURPOSE_COMPLETE, Messages: p.messages,
	}); deny {
		if userMessage != "" {
			return status.Error(codes.PermissionDenied, "policy denied LLM call: "+reason+": "+userMessage)
		}
		return status.Error(codes.PermissionDenied, "policy denied LLM call: "+reason)
	}
	p.tools, _ = s.policyFilterTools(ctx, policyhook.FilterToolsRequest{
		Scope: scope, ProviderID: p.providerID, ProviderType: p.provider.String(), Model: model,
		Purpose: llmv1.PolicyPurpose_POLICY_PURPOSE_COMPLETE, Messages: p.messages, Tools: p.tools,
	}, nil)
	return nil
}

/*
 * withLatestUserMessage guarantees the hook sees what the USER asked for.
 *
 * A content window is a size, not a filter on role: ContentLatest keeps one
 * message whatever it is, and on a tool-call check the newest message is the
 * assistant's turn carrying the tool call. So a hook asking for "the latest
 * message" was handed the assistant's, and the user's request -- the only
 * thing a policy can judge INTENT from -- was not in the window at all.
 *
 * That is not a host's setting to get wrong. A tool-call check exists to
 * decide whether what the user asked for may be done; shipping it without
 * the request makes every such hook decide on the tool name alone. A
 * purpose-inference hook asked about "list_tables" scored nothing in its
 * taxonomy, correctly, and allowed a request it would plainly have refused.
 *
 * So the latest user message is always included, oldest-first order kept, and
 * nothing is duplicated when the window already holds it. Windows stay honest
 * about SIZE -- this adds at most one message -- and hooks that want more ask
 * for more.
 */
func withLatestUserMessage(window, all []*llmv1.Message) []*llmv1.Message {
	for _, m := range window {
		if m.GetRole() == "user" {
			return window
		}
	}
	for i := len(all) - 1; i >= 0; i-- {
		if all[i].GetRole() != "user" {
			continue
		}
		// Oldest first: the window is in conversation order, and the user
		// message being restored came before everything in it.
		return append([]*llmv1.Message{all[i]}, window...)
	}
	return window
}

// policyToolDenial runs the tool-call policy for the agent loop. It returns
// the failed tool result text and true when the call must not execute.
func (s *LlmServer) policyToolDenial(ctx context.Context, aid, sid, turnID string, def *llmv1.ToolDefinition, tc *llmv1.ToolCall, readOnly bool) (string, bool) {
	if s.PolicyHooks == nil {
		return "", false
	}
	pr := policyRoundFrom(ctx)
	if pr == nil {
		pr = &policyRound{}
	}
	name := strings.TrimSpace(tc.GetName())
	if pr.allowed != nil && !pr.allowed[name] {
		return "tool " + name + " is not permitted by policy", true
	}
	cp := s.policyCheckPolicy(ctx, func(h policyhook.HookPolicies) *policyhook.CheckPolicy { return h.ToolCall })
	if !cp.ShouldCheck(pr.round) {
		return "", false
	}
	v, _ := s.policyGuard().CheckToolCall(ctx, policyhook.ToolCallRequest{
		Scope: policyScopeOf(s.scopeOrZero(ctx)), AgentID: aid, SessionID: sid, TurnID: turnID, Round: pr.round,
		ProviderID: pr.providerID, ProviderType: pr.providerType, Model: pr.model,
		Purpose: llmv1.PolicyPurpose_POLICY_PURPOSE_CHAT_STREAM, ReadOnly: readOnly,
		ToolCallID: tc.GetId(), Name: name, ArgumentsJSON: tc.GetArgumentsJson(), Tool: def,
		Mutation: def != nil && toolsurface.IsMutationTool(def), Delegated: def != nil && def.GetDelegateToClient() != nil,
		EntryPath: llmv1.PolicyEntryPath_POLICY_ENTRY_PATH_AGENT_LOOP,
		Messages:  withLatestUserMessage(cp.SelectMessages(pr.messages), pr.messages),
	})
	if v.Decision != policyhook.DecisionDeny {
		return "", false
	}
	if r := strings.TrimSpace(v.ReplacementToolResult); r != "" {
		return r, true
	}
	if r := strings.TrimSpace(v.Reason); r != "" {
		return r, true
	}
	return "tool call denied by policy", true
}

// emitDeniedToolFrames sends ToolExecutionStarted and a failed
// ToolExecutionFinished for a tool call that policy denied.
func emitDeniedToolFrames(turnID string, tc *llmv1.ToolCall, msg string, send func(*llmv1.ConversationStreamFrame) error) error {
	if send == nil {
		return nil
	}
	if err := send(&llmv1.ConversationStreamFrame{
		SchemaVersion: conversationevents.SchemaVersion,
		Frame:         &llmv1.ConversationStreamFrame_ToolExecutionStarted{ToolExecutionStarted: toolExecutionStarted(turnID, tc)},
	}); err != nil {
		return err
	}
	fin := &llmv1.EvToolExecutionFinished{
		TurnId: turnID, ToolCallId: tc.GetId(), Name: tc.GetName(), Success: false,
		ErrorMessage: proto.String(msg),
	}
	return send(&llmv1.ConversationStreamFrame{
		SchemaVersion: conversationevents.SchemaVersion,
		Frame:         &llmv1.ConversationStreamFrame_ToolExecutionFinished{ToolExecutionFinished: fin},
	})
}
