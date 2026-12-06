package server

// InvokeTool serves a single non-chat tool call: an RPC caller (e.g. a
// Connect client) names a registered builtin by name and gets back its
// content, without a chat turn or a stream. It calls through the tool
// surface (Surface.Call), the same permission check and dispatch the agent
// loop and MCP tools/call use; the surface runs the tool through the dispatch
// function InvokeTool supplies (toolexec.RunWithHandlers), or routes a
// turn-scoped tool such as submit_result to its turn's handler.
//
// It is also the side door for per-session tool gating: it is reachable by
// any client with a hand-crafted request. The surface refuses a tool that is
// not in the session's effective set, so hiding a tool from the model's list
// is also enforced here.

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/internal/toolsurface"
	"github.com/johnewart/pyxis/llmdlog"
	"github.com/johnewart/pyxis/toolseam"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// lookupToolDefinition finds a registered tool by name in the composed
// registry. Returns nil when the name is unknown.
func lookupToolDefinition(reg interface {
	Snapshot() []*llmv1.ToolDefinition
}, name string) *llmv1.ToolDefinition {
	if reg == nil {
		return nil
	}
	for _, d := range reg.Snapshot() {
		if d.GetName() == name {
			return d
		}
	}
	return nil
}

// toolKnown reports whether name is a registered or tenant executor tool.
func (s *LlmServer) toolKnown(tenantID, name string) bool {
	if lookupToolDefinition(s.Tools, name) != nil {
		return true
	}
	if s.ToolProviderHub != nil {
		for _, d := range s.ToolProviderHub.ExecutorDefinitions(tenantID) {
			if d.GetName() == name {
				return true
			}
		}
	}
	return false
}

// InvokeTool executes one registered builtin tool by name for a caller that
// is not running a chat turn. Incoming gRPC metadata is the only binding for
// which tenant/scope the tool reads: the scope is resolved from ctx exactly as
// for the chat loop, and no request body field can override it. The request's
// workspace_id field is ignored.
func (s *LlmServer) InvokeTool(ctx context.Context, req *llmv1.InvokeToolRequest) (*llmv1.InvokeToolResponse, error) {
	name := strings.TrimSpace(req.GetToolId())
	if name == "" {
		return nil, status.Error(codes.InvalidArgument, "tool_id is required")
	}
	sc, err := s.scope(ctx)
	if err != nil {
		llmdlog.Stdout("server", llmdlog.LevelWarn,
			"InvokeTool rejected: no tenant on incoming metadata: tool=%q session=%q err=%v",
			name, strings.TrimSpace(req.GetSessionId()), err)
		return nil, err
	}
	toolCtx := ctx

	sid := strings.TrimSpace(req.GetSessionId())
	inv := toolexec.Invocation{
		ToolCallID:    "invoke-tool-" + uuid.New().String(),
		Name:          name,
		ArgumentsJSON: req.GetArgumentsJson(),
		SessionID:     sid,
		ReadOnly:      false,
	}

	toolStarted := time.Now()
	var success bool
	var errMsg string
	dispatched := false
	defer func() {
		if dispatched {
			s.RecordToolUsageScoped(ctx, sc, name, ToolUsageSourceInvokeTool, sid, success, time.Since(toolStarted))
		}
	}()

	dispatch := func(dctx context.Context, def *llmv1.ToolDefinition, _ bool) (string, error) {
		dispatched = true
		bound := s.bindWorkspace(dctx, inv)
		// InvokeTool runs outside any chat turn; InvokeToolRequest carries no
		// turn id, so TurnID stays empty.
		bound.Origin = toolseam.OriginInvokeTool
		var content string
		content, success, errMsg = toolexec.RunWithHandlers(dctx, def, bound, s.handlerSet())
		return content, nil
	}
	res, callErr := s.toolSurface().Call(WithMCPDispatch(toolCtx, dispatch), s.surfaceRef(ctx, sid),
		toolsurface.ToolCall{ID: inv.ToolCallID, Name: name, ArgumentsJSON: req.GetArgumentsJson()})
	if callErr != nil {
		if !isNotOffered(callErr) {
			return nil, status.Errorf(codes.Internal, "tool %q: %v", name, callErr)
		}
		if sid != "" && s.toolKnown(sc.TenantID, name) {
			llmdlog.Stdout("server", llmdlog.LevelWarn,
				"InvokeTool refused: tool not in session's effective tool set: tool=%q session=%q scope=%s reason=%s",
				name, sid, sc.String(), "disabled_or_not_permitted_by_tool_policy")
			return nil, status.Errorf(codes.PermissionDenied,
				"tool %q is not available to session %q", name, sid)
		}
		// Generic refusal: name only the requested tool, never enumerate
		// registered or gated names.
		return nil, status.Errorf(codes.NotFound, "unknown tool %q", name)
	}
	content := res.Content
	if !dispatched {
		// A turn-scoped tool (submit_result) ran in its turn's handler.
		success = true
	}

	resp := &llmv1.InvokeToolResponse{
		ResultJson: content,
		IsError:    !success,
	}
	if errMsg != "" {
		resp.ErrorMessage = &errMsg
	}
	return resp, nil
}
