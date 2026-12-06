// Package roundhook is the shared per-turn registry that connects a CLI
// provider's stream reader (which sees the model's full assistant message)
// with the MCP server's round gate (which sees tools/call requests). Neither
// side imports the other: the provider registers a Turn under the session and
// agent ids, the MCP server looks it up by the ids on the request.
package roundhook

import (
	"context"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/trace"
)

// Turn is one running CLI turn.
type Turn struct {
	mu        sync.Mutex
	kill      func()
	announced chan struct{}
	isAnn     bool
	updated   chan struct{}
	names     []string
	gate      any
	stopped   bool
	// spanCtx is the span of the provider call running this turn. The CLI
	// calls tools over MCP in separate HTTP requests that carry no trace
	// context; the MCP server parents their spans on this one.
	spanCtx trace.SpanContext
}

// SetSpanContext records the span of the provider call running this turn.
func (t *Turn) SetSpanContext(sc trace.SpanContext) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.spanCtx = sc
}

// SpanContext returns the span of the provider call running this turn
// (invalid when tracing is off).
func (t *Turn) SpanContext() trace.SpanContext {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.spanCtx
}

// Announce records the tool_use names of the assistant message in order.
// Each assistant message of the turn replaces the previous round.
func (t *Turn) Announce(names []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.names = append([]string(nil), names...)
	if !t.isAnn {
		t.isAnn = true
		close(t.announced)
	}
	close(t.updated)
	t.updated = make(chan struct{})
}

// Updated returns a channel closed by the next Announce (every assistant
// message of the turn announces its round, the latest replaces the earlier).
func (t *Turn) Updated() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.updated
}

// Announced is closed once the assistant message was announced.
func (t *Turn) Announced() <-chan struct{} { return t.announced }

// Names returns the announced tool names (nil before the announcement).
func (t *Turn) Names() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.names...)
}

// Stop stops the CLI process of the turn (the provider's kill function)
// because a terminal tool ended the turn. The provider checks Stopped so that
// a stream cut short this way counts as a normal end, not a failure.
func (t *Turn) Stop() {
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()
	if t.kill != nil {
		t.kill()
	}
}

// Stopped reports whether Stop ended the turn.
func (t *Turn) Stopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

// Gate returns the turn's gate, creating it with mk on first use.
func (t *Turn) Gate(mk func() any) any {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gate == nil {
		t.gate = mk()
	}
	return t.gate
}

type ctxKey struct{}

// WithTurn returns a copy of ctx carrying t.
func WithTurn(ctx context.Context, t *Turn) context.Context {
	return context.WithValue(ctx, ctxKey{}, t)
}

// FromContext returns the turn stored in ctx, or nil.
func FromContext(ctx context.Context) *Turn {
	t, _ := ctx.Value(ctxKey{}).(*Turn)
	return t
}

var (
	mu    sync.Mutex
	turns = map[string]*Turn{}
)

// Begin registers a turn under every non-empty key and returns it with a
// function that unregisters it. kill stops the CLI process tree.
func Begin(kill func(), keys ...string) (*Turn, func()) {
	t := &Turn{kill: kill, announced: make(chan struct{}), updated: make(chan struct{})}
	var ks []string
	mu.Lock()
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			turns[k] = t
			ks = append(ks, k)
		}
	}
	mu.Unlock()
	return t, func() {
		mu.Lock()
		defer mu.Unlock()
		for _, k := range ks {
			if turns[k] == t {
				delete(turns, k)
			}
		}
	}
}

// Lookup returns the running turn for the first key that has one, or nil.
func Lookup(keys ...string) *Turn {
	mu.Lock()
	defer mu.Unlock()
	for _, k := range keys {
		if t, ok := turns[strings.TrimSpace(k)]; ok && k != "" {
			return t
		}
	}
	return nil
}
