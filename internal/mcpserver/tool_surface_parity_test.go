package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// TestToolSurfaceParityAcrossPaths drives the REAL paths: the provider round
// (Turn.ForRound), MCP tools/list and tools/call over HTTP, ListSessionTools
// and InvokeTool, and asserts they agree for every session and turn state. If
// handleToolsList, handleToolsCall, ListSessionTools or InvokeTool stopped
// going through the surface, one of these comparisons would fail.
func TestToolSurfaceParityAcrossPaths(t *testing.T) {
	ht, _, llmSrv := mcpDisabledToolsHarnessWithLLM(t)
	sc := serverutil.Scope{TenantID: disabledToolsWorkspace}
	ctx := sc.IncomingContext(context.Background())
	spec := func() *llmv1.ResultSpec {
		return &llmv1.ResultSpec{JsonSchema: `{"type":"object"}`}
	}

	cases := []struct {
		name  string
		agent string
		turn  *toolsurface.TurnOptions
		round toolsurface.RoundInfo
	}{
		{name: "plain", agent: controlAgentID},
		{name: "tools disabled", agent: disabledAgentID},
		{name: "read-only turn", agent: controlAgentID, turn: &toolsurface.TurnOptions{ReadOnly: true}},
		{name: "disable_tools turn", agent: controlAgentID, turn: &toolsurface.TurnOptions{DisableTools: true, ResultSpec: spec()}},
		{name: "ResultSpec turn", agent: controlAgentID, turn: &toolsurface.TurnOptions{ResultSpec: spec()}},
		{name: "wrap-up round", agent: controlAgentID, turn: &toolsurface.TurnOptions{ResultSpec: spec()}, round: toolsurface.RoundInfo{Final: true}},
	}
	sorted := func(in []string) []string {
		out := append([]string{}, in...)
		sort.Strings(out)
		return out
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent := tc.agent
			opts := toolsurface.TurnOptions{}
			if tc.turn != nil {
				opts = *tc.turn
			}
			turn, err := llmSrv.Surface().BeginTurn(toolsurface.SessionRef{ID: tc.agent, TenantID: disabledToolsWorkspace}, opts)
			if err != nil {
				t.Fatal(err)
			}
			defer turn.End()
			round := turn.ForRound(ctx, tc.round)

			mcpNames := listToolNames(t, ht, tc.agent)
			resp, err := llmSrv.ListSessionTools(ctx, &llmv1.ListSessionToolsRequest{SessionId: tc.agent})
			if err != nil {
				t.Fatalf("ListSessionTools: %v", err)
			}
			var sessNames []string
			for _, d := range resp.GetTools() {
				sessNames = append(sessNames, d.GetName())
			}
			if want := sorted(round.Names()); !reflect.DeepEqual(sorted(mcpNames), want) || !reflect.DeepEqual(sorted(sessNames), want) {
				t.Fatalf("round %v, MCP tools/list %v, ListSessionTools %v must agree", want, sorted(mcpNames), sorted(sessNames))
			}
			if got := containsName(mcpNames, common.SubmitResultToolName); got != (tc.turn != nil && tc.turn.ResultSpec != nil && !tc.turn.DisableTools && !tc.round.Final) {
				t.Fatalf("submit_result listed=%v in state %q", got, tc.name)
			}

			// Call accepts exactly the listed tools on MCP tools/call and
			// InvokeTool. probe_tool is a harmless webhook and is always a
			// candidate; write_file and read_code must follow the lists.
			for _, n := range []string{disabledProbeTool, "read_code", "write_file", "no_such_tool"} {
				listed := round.Has(n)
				mcpAccepted := mcpCallAccepted(t, ht, tc.agent, n)
				_, ierr := llmSrv.InvokeTool(ctx, &llmv1.InvokeToolRequest{SessionId: &agent, ToolId: n, ArgumentsJson: `{}`})
				if n == disabledProbeTool {
					if mcpAccepted != listed {
						t.Fatalf("MCP tools/call(%s) accepted=%v, listed=%v", n, mcpAccepted, listed)
					}
					if (ierr == nil) != listed {
						t.Fatalf("InvokeTool(%s) err=%v, listed=%v", n, ierr, listed)
					}
					continue
				}
				if !listed {
					if mcpAccepted {
						t.Fatalf("MCP tools/call accepted unlisted %s", n)
					}
					if ierr == nil {
						t.Fatalf("InvokeTool accepted unlisted %s", n)
					}
				}
			}
		})
	}
}

// mcpCallAccepted reports whether tools/call ran name: no RPC error and the
// content is not an error result.
func mcpCallAccepted(t *testing.T, ht *httptest.Server, agent, name string) bool {
	t.Helper()
	status, env := postMCP(t, ht, agent, "tools/call", map[string]any{"name": name, "arguments": map[string]any{}})
	if status != http.StatusOK || env.Error != nil {
		return false
	}
	var res struct {
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(env.Result, &res); err != nil {
		t.Fatalf("decode tools/call result: %v", err)
	}
	return !res.IsError
}
