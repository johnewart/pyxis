package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/server"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/tooldelegate"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/toolregistry"
	"github.com/johnewart/pyxis/toolseam"
)

// tools/call installs the turn's TurnControl: an end request from a terminal
// tool is recorded, a NEVER tool's ends_turn is not.
func TestMCPToolsCallRecordsEndRequest(t *testing.T) {
	const workspace = "ws-mcp-end-request"
	mgr, db := testManager(t)
	if err := mgr.EnsureSession(context.Background(), &llmv1.EnsureSessionRequest{SessionId: "agent_end_req"}, serverutil.Scope{TenantID: workspace}); err != nil {
		t.Fatal(err)
	}
	llm := &server.LlmServer{
		Tools:           toolregistry.New(),
		SessionRuntimes: mgr,
		Handlers:        toolexec.NewHandlers(),
		ToolWaits:       tooldelegate.NewRegistry(),
	}
	for name, kind := range map[string]llmv1.TerminalKind{
		"term_tool":  llmv1.TerminalKind_TERMINAL_KIND_ALWAYS,
		"plain_tool": llmv1.TerminalKind_TERMINAL_KIND_NEVER,
	} {
		if err := llm.Tools.Register(&llmv1.ToolDefinition{
			Name:                 name,
			ParametersSchemaJson: `{"type":"object","properties":{}}`,
			TerminalKind:         kind,
			Execution:            &llmv1.ToolDefinition_InlineBuiltin{InlineBuiltin: &llmv1.ToolExecutionInlineBuiltin{}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := llm.Handlers.Register(name, func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
			return toolexec.Result{Content: "ok", EndsTurn: true}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var got []toolseam.EndTurnRequest
	srv := New(Config{DB: db, SessionRuntimes: mgr, LLM: llm, OnEndRequest: func(_ string, rq toolseam.EndTurnRequest) {
		mu.Lock()
		got = append(got, rq)
		mu.Unlock()
	}})
	ht := httptest.NewServer(srv.Handler())
	t.Cleanup(ht.Close)

	call := func(name string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": map[string]any{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, ht.URL+"/mcp", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Llmd-Agent-Id", "agent_end_req")
		serverutil.Scope{TenantID: workspace}.ApplyHTTPHeader(req.Header)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status %d", name, resp.StatusCode)
		}
	}
	call("plain_tool")
	mu.Lock()
	n := len(got)
	mu.Unlock()
	if n != 0 {
		t.Fatalf("NEVER tool recorded %d end requests, want 0", n)
	}
	call("term_tool")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].ToolName != "term_tool" {
		t.Fatalf("recorded end requests = %+v, want one for term_tool", got)
	}
}
