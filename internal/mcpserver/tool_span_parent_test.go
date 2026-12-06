package mcpserver

import (
	"context"
	"net/http/httptest"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/johnewart/pyxis/internal/llm/common/roundhook"
)

// Regression: a CLI provider calls tools over MCP in HTTP requests with no
// trace context, so each tool.execute span started a trace of its own and a
// pipeline trace showed a provider call with nothing inside it. The span is
// now parented on the provider call running the session's turn.
func TestToolsCallSpanIsChildOfRunningCLITurn(t *testing.T) {
	_, mgr, llm := mcpDisabledToolsHarnessWithLLM(t)
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	llm.Tracer = tp.Tracer("test")
	mcp := New(Config{SessionRuntimes: mgr, LLM: llm})
	ht := httptest.NewServer(mcp.Handler())
	t.Cleanup(ht.Close)

	_, provider := tp.Tracer("test").Start(context.Background(), "provider.chat_stream")
	turn, end := roundhook.Begin(func() {}, controlAgentID)
	defer end()
	turn.SetSpanContext(provider.SpanContext())

	postMCP(t, ht, controlAgentID, "tools/call", map[string]any{"name": disabledProbeTool, "arguments": map[string]any{}})
	provider.End()

	for _, s := range rec.Ended() {
		if s.Name() != "tool.execute" {
			continue
		}
		if s.Parent().SpanID() != provider.SpanContext().SpanID() || s.SpanContext().TraceID() != provider.SpanContext().TraceID() {
			t.Fatalf("tool.execute parent = %v, want the turn's provider span %v", s.Parent(), provider.SpanContext())
		}
		return
	}
	t.Fatalf("no tool.execute span recorded: %v", rec.Ended())
}
