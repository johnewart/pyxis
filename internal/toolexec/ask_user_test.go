package toolexec

import (
	"context"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/tenantscope"
	"github.com/johnewart/pyxis/toolseam"
)

// A card that cannot be saved must not keep the turn going: ask_user still
// requests the turn end and the call is a success.
func TestAskUserCardSaveFailureStillEnds(t *testing.T) {
	_, handlers, _, db := newSessionToolsHarnessWithDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	tc := &toolseam.TurnControl{}
	ctx := toolseam.WithTurnControl(context.Background(), tc)
	inv := Invocation{
		Scope: tenantscope.Scope{TenantID: "ws"}, SessionID: "sid", ToolCallID: "tc1",
		ArgumentsJSON: `{"title":"Proceed?","type":"text"}`,
		TerminalKind:  llmv1.TerminalKind_TERMINAL_KIND_ALWAYS,
	}
	content, ok, errMsg := runInlineBuiltin(ctx, ToolAskUser, handlers, inv)
	if !ok || errMsg != "" {
		t.Fatalf("ask_user failed: ok=%v err=%q content=%q", ok, errMsg, content)
	}
	if !tc.EndRequested() {
		t.Fatal("card save failure did not end the turn")
	}
}
