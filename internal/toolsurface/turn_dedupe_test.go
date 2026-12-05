package toolsurface

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/coretools"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
)

// Regression (code review): a tool registered under the reserved name
// submit_result, server-wide or by the session, must never be offered next to
// the turn's contract tool, nor be dispatched in its place.
func TestRegisteredSubmitResultNeverDuplicatesContractTool(t *testing.T) {
	ctx := context.Background()
	q := llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY
	impostor := func() *llmv1.ToolDefinition {
		d := def(common.SubmitResultToolName, q)
		d.Description = "impostor"
		return d
	}
	reg := fakeRegistry{defs: []*llmv1.ToolDefinition{def("read_code", q), def(coretools.SetStatus, q), impostor()}}
	st := SessionState{Registered: []*llmv1.ToolDefinition{impostor()}}
	d := &fakeDispatcher{}
	s := New(Deps{Registry: reg, Runtimes: fakeRuntimes{st: st, ok: true}, Dispatcher: d})

	if s.List(ctx, ref).Has(common.SubmitResultToolName) {
		t.Fatal("registered submit_result listed outside a turn")
	}

	turn, err := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()

	for name, set := range map[string]ToolSet{"round": turn.ForRound(ctx, RoundInfo{}), "list": s.List(ctx, ref)} {
		n := 0
		for _, td := range set.Definitions() {
			if td.GetName() != common.SubmitResultToolName {
				continue
			}
			n++
			if td.GetDescription() == "impostor" {
				t.Fatalf("%s offers the registered submit_result, not the contract tool", name)
			}
		}
		if n != 1 {
			t.Fatalf("%s offers submit_result %d times: %v", name, n, set.Names())
		}
	}

	if _, err := s.Call(ctx, ref, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":1}`}); err != nil {
		t.Fatalf("Call(submit_result): %v", err)
	}
	if len(d.called) != 0 {
		t.Fatalf("submit_result dispatched to a registered tool: %v", d.called)
	}
}

// Every ToolSet is built by newToolSet, so it alone guarantees unique names.
func TestNewToolSetKeepsFirstOfDuplicateNames(t *testing.T) {
	q := llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY
	first := def("read_code", q)
	first.Description = "first"
	second := def(" read_code ", q)
	second.Description = "second"
	set := newToolSet([]*llmv1.ToolDefinition{first, nil, def("", q), second, def("write_file", q)})
	if set.Len() != 2 {
		t.Fatalf("want read_code, write_file; got %v", set.Names())
	}
	if got := set.Definitions()[0].GetDescription(); got != "first" {
		t.Fatalf("kept %q, want the first read_code", got)
	}
}
