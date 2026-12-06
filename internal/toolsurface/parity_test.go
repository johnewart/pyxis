package toolsurface

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"github.com/johnewart/pyxis/coretools"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
)

func sorted(names []string) []string {
	out := append([]string(nil), names...)
	sort.Strings(out)
	return out
}

// TestToolSurfaceParity: for every session and turn state, the tools a
// provider round is offered, MCP tools/list and ListSessionTools (both
// Surface.List) agree, apart from the documented policy FilterTools
// difference, and Call accepts exactly the offered tools.
func TestToolSurfaceParity(t *testing.T) {
	ctx := context.Background()
	dropReadCode := func(_ context.Context, _ RoundInfo, in []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
		var out []*llmv1.ToolDefinition
		for _, d := range in {
			if d.GetName() != "read_code" {
				out = append(out, d)
			}
		}
		return out
	}
	mine := []*llmv1.ToolDefinition{def("mine", llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY)}

	cases := []struct {
		name       string
		state      SessionState
		turn       *TurnOptions // nil: no turn started
		round      RoundInfo
		policyDiff []string // names List shows but the round does not
		wantSubmit bool
	}{
		{name: "plain", state: SessionState{}},
		{name: "tools disabled", state: SessionState{Disabled: map[string]struct{}{"read_code": {}, coretools.AskUser: {}}}},
		{name: "tool policy", state: SessionState{Registered: mine, PolicyName: PolicyProfileOnlyName}},
		{name: "read-only turn", state: SessionState{}, turn: &TurnOptions{ReadOnly: true}},
		{name: "disable_tools turn", state: SessionState{}, turn: &TurnOptions{DisableTools: true, ResultSpec: resultSpec()}},
		{name: "ResultSpec turn", state: SessionState{}, turn: &TurnOptions{ResultSpec: resultSpec()}, wantSubmit: true},
		{name: "wrap-up round", state: SessionState{}, turn: &TurnOptions{ResultSpec: resultSpec()}, round: RoundInfo{Final: true}},
		{name: "policy FilterTools", state: SessionState{}, turn: &TurnOptions{ResultSpec: resultSpec(), FilterTools: dropReadCode},
			policyDiff: []string{"read_code"}, wantSubmit: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testSurface(tc.state, true)
			var round ToolSet
			if tc.turn == nil {
				round = s.List(ctx, ref)
			} else {
				turn, err := s.BeginTurn(ref, *tc.turn)
				if err != nil {
					t.Fatal(err)
				}
				defer turn.End()
				round = turn.ForRound(ctx, tc.round)
			}
			mcpList := s.List(ctx, ref)
			sessionList := s.List(ctx, ref)

			if !reflect.DeepEqual(sorted(mcpList.Names()), sorted(sessionList.Names())) {
				t.Fatalf("MCP list %v != ListSessionTools %v", mcpList.Names(), sessionList.Names())
			}
			want := sorted(append(append([]string(nil), round.Names()...), tc.policyDiff...))
			if got := sorted(mcpList.Names()); !reflect.DeepEqual(got, want) {
				t.Fatalf("list %v, want round %v + policy diff %v", got, round.Names(), tc.policyDiff)
			}
			if round.Has(common.SubmitResultToolName) != tc.wantSubmit {
				t.Fatalf("submit_result offered=%v want %v (%v)", round.Has(common.SubmitResultToolName), tc.wantSubmit, round.Names())
			}

			// Call accepts exactly the offered tools, on the loop path and on
			// the MCP path (read-only bridge option is a no-op restriction
			// for names already offered).
			candidates := append(mcpList.Names(), "read_code", "write_file", "mine", "nope", common.SubmitResultToolName)
			for _, n := range candidates {
				for _, mcp := range []bool{false, true} {
					var opts []ListOption
					if mcp && tc.turn != nil && tc.turn.ReadOnly {
						opts = append(opts, ListReadOnly())
					}
					_, err := s.Call(ctx, ref, ToolCall{Name: n, ArgumentsJSON: `{}`}, opts...)
					accepted := !errors.Is(err, ErrNotOffered)
					if err != nil && accepted {
						t.Fatalf("Call(%s): %v", n, err)
					}
					if accepted != round.Has(n) {
						t.Fatalf("Call(%s) accepted=%v but round offers %v", n, accepted, round.Names())
					}
				}
			}
		})
	}
}

// submit_result is a protected built-in, offered only in a turn with a ResultSpec.
func TestSubmitResultProtectedAndTurnScoped(t *testing.T) {
	ctx := context.Background()
	spec, err := common.SubmitResultTool(resultSpec())
	if err != nil {
		t.Fatal(err)
	}
	if !spec.GetProtected() || !common.SubmitResultPlaceholder().GetProtected() {
		t.Fatal("submit_result is not protected")
	}
	s, _ := testSurface(SessionState{}, true)
	with, err := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	if err != nil {
		t.Fatal(err)
	}
	if !with.ForRound(ctx, RoundInfo{}).Has(common.SubmitResultToolName) {
		t.Fatal("ResultSpec turn lacks submit_result")
	}
	with.End()
	without, err := s.BeginTurn(ref, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer without.End()
	if without.ForRound(ctx, RoundInfo{}).Has(common.SubmitResultToolName) {
		t.Fatal("turn without ResultSpec offers submit_result")
	}
	if s.ClientTools([]*llmv1.ToolDefinition{spec}).Len() != 0 {
		t.Fatal("ClientTools kept a protected turn-scoped tool")
	}
}

// TestPolicyFilterToolsNotAppliedToListButEnforcedAtCall documents the one
// per-surface difference: MCP tools/list shows a tool the policy hook removed
// from the round, and Call refuses it.
func TestPolicyFilterToolsNotAppliedToListButEnforcedAtCall(t *testing.T) {
	ctx := context.Background()
	s, d := testSurface(SessionState{}, true)
	turn, err := s.BeginTurn(ref, TurnOptions{FilterTools: func(_ context.Context, _ RoundInfo, in []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
		var out []*llmv1.ToolDefinition
		for _, x := range in {
			if x.GetName() != "write_file" {
				out = append(out, x)
			}
		}
		return out
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	if turn.ForRound(ctx, RoundInfo{}).Has("write_file") {
		t.Fatal("round offers a tool the policy removed")
	}
	if !s.List(ctx, ref).Has("write_file") {
		t.Fatal("list hides a policy-filtered tool; the documented difference is that it does not")
	}
	if _, err := s.Call(ctx, ref, ToolCall{Name: "write_file"}); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("Call of a policy-filtered tool: %v", err)
	}
	if len(d.called) != 0 {
		t.Fatalf("policy-filtered tool dispatched: %v", d.called)
	}
}
