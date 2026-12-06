package mcpserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// callToolText runs tools/call through post and returns the text content.
func callToolText(t *testing.T, post func(string, any) (int, mcpEnvelope), name string, args map[string]any) string {
	t.Helper()
	status, env := post("tools/call", map[string]any{"name": name, "arguments": args})
	if status != http.StatusOK || env.Error != nil {
		t.Fatalf("tools/call %s: status=%d err=%+v", name, status, env.Error)
	}
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Content) == 0 {
		t.Fatalf("tools/call %s: no content", name)
	}
	return res.Content[0].Text
}

// A provider that reaches llmd only over MCP (Claude Code style) can finish a
// typed-result turn: submit_result is in tools/list, an invalid submission
// returns the validation errors, a valid one ends the turn with a TurnResult.
func TestMCPOnlyProviderSubmitResult(t *testing.T) {
	ht, _, llmSrv := mcpDisabledToolsHarnessWithLLM(t)
	post := func(method string, params any) (int, mcpEnvelope) {
		return postMCP(t, ht, controlAgentID, method, params)
	}

	if containsName(listToolNames(t, ht, controlAgentID), common.SubmitResultToolName) {
		t.Fatal("submit_result listed outside a ResultSpec turn")
	}
	if status, env := post("tools/call", map[string]any{"name": common.SubmitResultToolName, "arguments": map[string]any{"n": 1}}); status == http.StatusOK && env.Error == nil {
		t.Fatal("submit_result callable outside a ResultSpec turn")
	}

	turn, err := llmSrv.Surface().BeginTurn(
		toolsurface.SessionRef{ID: controlAgentID, TenantID: disabledToolsWorkspace},
		toolsurface.TurnOptions{ResultSpec: &llmv1.ResultSpec{
			JsonSchema: `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`,
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()

	if !containsName(listToolNames(t, ht, controlAgentID), common.SubmitResultToolName) {
		t.Fatal("tools/list during a ResultSpec turn lacks submit_result")
	}

	text := callToolText(t, post, common.SubmitResultToolName, map[string]any{"n": "not-an-int"})
	if !strings.Contains(text, "rejected by schema validation") {
		t.Fatalf("invalid submission reply = %q, want validation errors", text)
	}
	if turn.Ended() {
		t.Fatal("turn ended on an invalid submission")
	}

	text = callToolText(t, post, common.SubmitResultToolName, map[string]any{"n": 7})
	if !strings.Contains(text, "accepted") {
		t.Fatalf("valid submission reply = %q", text)
	}
	if !turn.Ended() {
		t.Fatal("turn not done after a valid submission")
	}
	res, outcome := turn.Result(false)
	if outcome != "valid" || res.GetJson() != `{"n":7}` {
		t.Fatalf("TurnResult = %v outcome=%s, want json {\"n\":7}", res, outcome)
	}
}
