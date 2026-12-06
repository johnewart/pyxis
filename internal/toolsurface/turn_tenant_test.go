package toolsurface

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/internal/llm/common"
)

func TestTurnsAreKeyedByTenant(t *testing.T) {
	ctx := context.Background()
	s, _ := testSurface(SessionState{}, true)
	a := SessionRef{ID: "same", TenantID: "tenant-a"}
	b := SessionRef{ID: "same", TenantID: "tenant-b"}

	ta, err := s.BeginTurn(a, TurnOptions{ResultSpec: resultSpec(), DisableTools: true})
	if err != nil {
		t.Fatal(err)
	}
	defer ta.End()

	if !s.HasTurn(a) || !s.ToolsDisabled(a) {
		t.Fatal("tenant a should have a tools-disabled turn")
	}
	if s.HasTurn(b) || s.ToolsDisabled(b) {
		t.Fatal("tenant b must not see tenant a's turn")
	}
	if s.List(ctx, b).Has(common.SubmitResultToolName) {
		t.Fatal("tenant b list shows tenant a's submit_result")
	}
	if _, err := s.Call(ctx, b, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":1}`}); err == nil {
		t.Fatal("tenant b submit_result must not reach tenant a's turn")
	}

	tb, err := s.BeginTurn(b, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tb.End()
	if !s.HasTurn(a) {
		t.Fatal("ending tenant b's turn removed tenant a's")
	}
}
