package toolseam

import (
	"context"
	"sync"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/llmdlog"
)

// EndTurnRequest records one tool's request to end the current chat turn.
type EndTurnRequest struct {
	ToolCallID string
	ToolName   string
	// Source names the dispatch path that observed the request
	// ("inline", "executor", "provider", "client").
	Source string
	// Reason says why the turn ends, for logs and the failed turn result.
	Reason string
}

// TurnControl collects end-turn requests from the tool calls of one agent-loop
// round. The loop installs one per round with WithTurnControl, runs every tool
// call in the round, then checks EndRequested: if any successful tool asked to
// end the turn, the loop stops instead of querying the model again.
//
// Only dispatch code calls RequestEnd. Handlers ask by returning
// Result{EndsTurn: true}; executors and clients by setting ends_turn on their
// result message. Failed results never end the turn. Safe for concurrent use.
type TurnControl struct {
	mu       sync.Mutex
	requests []EndTurnRequest
}

// RequestEnd records an end-turn request. Safe on a nil receiver (no-op), so
// dispatch paths with no installed TurnControl need no special-casing.
func (t *TurnControl) RequestEnd(req EndTurnRequest) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.requests = append(t.requests, req)
	t.mu.Unlock()
}

// EndRequested reports whether any tool this round asked to end the turn.
func (t *TurnControl) EndRequested() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.requests) > 0
}

// Requests returns a copy of the recorded end-turn requests, in arrival order.
func (t *TurnControl) Requests() []EndTurnRequest {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]EndTurnRequest(nil), t.requests...)
}

// First returns the earliest recorded end-turn request, and false when there
// is none. The round planner reads it to learn who decided the turn's end.
func (t *TurnControl) First() (EndTurnRequest, bool) {
	if t == nil {
		return EndTurnRequest{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.requests) == 0 {
		return EndTurnRequest{}, false
	}
	return t.requests[0], true
}

// toolErrorLog reports a tool misusing the end-turn contract. Tests replace it.
var toolErrorLog = func(format string, args ...any) {
	llmdlog.Stdout("toolseam", llmdlog.LevelError, format, args...)
}

// RequestEndFromResult handles a tool result that says ends_turn. Only a
// POSSIBLY terminal tool may end the turn by its result (an ALWAYS tool ends
// it regardless): for a NEVER tool the claim is logged as a tool error and no
// end is requested. It reports whether an end was requested.
func RequestEndFromResult(ctx context.Context, kind llmv1.TerminalKind, req EndTurnRequest) bool {
	if kind != llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY && kind != llmv1.TerminalKind_TERMINAL_KIND_ALWAYS {
		toolErrorLog("tool returned ends_turn but is not terminal: tool=%q call=%q source=%s kind=%s; the turn continues",
			req.ToolName, req.ToolCallID, req.Source, kind)
		return false
	}
	TurnControlFrom(ctx).RequestEnd(req)
	return true
}

type terminalKindKey struct{}

// WithTerminalKind attaches the called tool's declared terminal kind to ctx,
// for dispatch paths that receive no ToolDefinition (the provider hub).
func WithTerminalKind(ctx context.Context, kind llmv1.TerminalKind) context.Context {
	return context.WithValue(ctx, terminalKindKey{}, kind)
}

// TerminalKindFrom returns the kind set by WithTerminalKind, NEVER when none.
func TerminalKindFrom(ctx context.Context) llmv1.TerminalKind {
	k, _ := ctx.Value(terminalKindKey{}).(llmv1.TerminalKind)
	return k
}

// turnControlKey is the unexported context key for TurnControl; the only way
// to set or read it is WithTurnControl / TurnControlFrom.
type turnControlKey struct{}

// WithTurnControl attaches tc to ctx for one agent-loop round. nil tc ⇒ ctx unchanged.
func WithTurnControl(ctx context.Context, tc *TurnControl) context.Context {
	if tc == nil {
		return ctx
	}
	return context.WithValue(ctx, turnControlKey{}, tc)
}

// TurnControlFrom returns the TurnControl on ctx, or nil when none is
// installed (MCP, InvokeTool, and any path outside the chat loop). The nil
// result is still safe to call RequestEnd on.
func TurnControlFrom(ctx context.Context) *TurnControl {
	tc, _ := ctx.Value(turnControlKey{}).(*TurnControl)
	return tc
}
