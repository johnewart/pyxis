package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/internal/toolresult"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// toolSurface returns the server's single tool surface, built on first use so
// servers constructed as struct literals (tests) work.
func (s *LlmServer) toolSurface() *toolsurface.Surface {
	s.surfaceOnce.Do(func() {
		s.surface = toolsurface.New(toolsurface.Deps{
			Registry:   surfaceRegistry{s},
			Executors:  surfaceExecutors{s},
			Runtimes:   surfaceRuntimes{s},
			Dispatcher: surfaceDispatcher{s},
		})
	})
	return s.surface
}

// surfaceRef names sessionID (with the tenant from ctx) for the surface.
func (s *LlmServer) surfaceRef(ctx context.Context, sessionID string) toolsurface.SessionRef {
	return toolsurface.SessionRef{ID: strings.TrimSpace(sessionID), TenantID: s.scopeOrZero(ctx).TenantID}
}

type surfaceRegistry struct{ s *LlmServer }

func (r surfaceRegistry) Snapshot() []*llmv1.ToolDefinition { return r.s.registeredTools() }

type surfaceExecutors struct{ s *LlmServer }

func (e surfaceExecutors) ExecutorDefinitions(tenantID string) []*llmv1.ToolDefinition {
	if e.s.ToolProviderHub == nil {
		return nil
	}
	return e.s.ToolProviderHub.ExecutorDefinitions(tenantID)
}

type surfaceRuntimes struct{ s *LlmServer }

func (r surfaceRuntimes) SessionState(ctx context.Context, ref toolsurface.SessionRef) (toolsurface.SessionState, bool) {
	if r.s.SessionRuntimes == nil {
		return toolsurface.SessionState{}, false
	}
	ma, ok := r.s.runtimeFor(ctx, ref.ID)
	if !ok {
		return toolsurface.SessionState{}, false
	}
	return toolsurface.SessionState{
		TenantID:   ma.Scope.TenantID,
		Registered: ma.Tools.Snapshot(),
		Disabled:   ma.DisabledToolSet(),
		PolicyName: ma.ToolPolicyName(),
		ReadOnly:   ma.ReadOnly(),
	}, true
}

// loopCall carries what executeToolForStream needs for one tool call that the
// ChatStream loop routes through Surface.Call. The surface's Dispatcher reads
// it from the call's context; success is written back for the loop.
type loopCall struct {
	aid         string
	turnID      string
	tc          *llmv1.ToolCall
	send        func(*llmv1.ConversationStreamFrame) error
	compression toolresult.Settings

	success bool
}

type loopCallKey struct{}

func withLoopCall(ctx context.Context, lc *loopCall) context.Context {
	return context.WithValue(ctx, loopCallKey{}, lc)
}

func loopCallFrom(ctx context.Context) *loopCall {
	lc, _ := ctx.Value(loopCallKey{}).(*loopCall)
	return lc
}

// Surface is the server's single tool surface, for the MCP bridge.
func (s *LlmServer) Surface() *toolsurface.Surface { return s.toolSurface() }

// MCPDispatchFunc runs one MCP tools/call tool that the surface accepted.
type MCPDispatchFunc func(ctx context.Context, def *llmv1.ToolDefinition, readOnly bool) (string, error)

type mcpDispatchKey struct{}

// WithMCPDispatch makes Surface.Call route an accepted non-turn tool to fn
// (the MCP bridge's own execution path) instead of the ChatStream loop.
func WithMCPDispatch(ctx context.Context, fn MCPDispatchFunc) context.Context {
	return context.WithValue(ctx, mcpDispatchKey{}, fn)
}

type surfaceDispatcher struct{ s *LlmServer }

// Dispatch runs a non-turn-scoped tool for the ChatStream loop.
func (d surfaceDispatcher) Dispatch(ctx context.Context, session toolsurface.SessionRef, def *llmv1.ToolDefinition, call toolsurface.ToolCall, readOnly bool) (string, error) {
	lc := loopCallFrom(ctx)
	if lc == nil {
		if fn, ok := ctx.Value(mcpDispatchKey{}).(MCPDispatchFunc); ok && fn != nil {
			return fn(ctx, def, readOnly)
		}
		return "", fmt.Errorf("tool %q: no dispatch context (only the ChatStream loop dispatches through this surface)", call.Name)
	}
	content, success, err := d.s.executeToolForStream(ctx, lc.aid, session.ID, lc.turnID, def, lc.tc, readOnly, lc.send, lc.compression)
	lc.success = success
	return content, err
}

// refuseUnoffered answers a call the surface did not accept (ErrNotOffered):
// the loop keeps the refusal texts and frames it produced before the surface
// existed. def is the session's effective definition of the tool, nil if it has
// none. policyAllowed is the round's FilterTools decision (nil: nothing removed).
func (s *LlmServer) refuseUnoffered(ctx context.Context, def *llmv1.ToolDefinition, tc *llmv1.ToolCall, readOnly bool, policyAllowed map[string]bool, turnID string, send func(*llmv1.ConversationStreamFrame) error) (string, error) {
	name := strings.TrimSpace(tc.GetName())
	switch {
	case def != nil && readOnly && toolsurface.IsMutationTool(def):
		return toolexec.ReadOnlyMutationError, nil
	case def != nil && policyAllowed != nil && !policyAllowed[name]:
		msg := "tool " + name + " is not permitted by policy"
		if turnID != "" || def.GetDelegateToClient() != nil {
			if err := emitDeniedToolFrames(turnID, tc, msg, send); err != nil {
				return "", err
			}
		}
		return msg, nil
	default:
		return "tool is not registered", nil
	}
}

// isReadOnlyPolicy reports whether err is the surface's refusal under the session read-only policy.
func isReadOnlyPolicy(err error) bool { return errors.Is(err, toolsurface.ErrReadOnlyPolicy) }

// readOnlyPolicyMessage is the failed tool result for a call refused by the
// session read-only policy. It never ends the turn.
func readOnlyPolicyMessage(name string) string {
	return "tool " + name + " is not permitted: this session is read-only"
}

// isNotOffered reports whether err is the surface's refusal of an unoffered tool.
func isNotOffered(err error) bool { return errors.Is(err, toolsurface.ErrNotOffered) }
