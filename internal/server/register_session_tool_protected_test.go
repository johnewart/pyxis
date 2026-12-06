package server

import (
	"context"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/toolregistry"
)

func TestRegisterSessionToolRejectsProtectedBuiltin(t *testing.T) {
	ctx := testScope.IncomingContext(context.Background())
	mgr, db := sessionManagerWithSQLite(t, session.HubOptions{})
	const sid = "agent_protected_reg"
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: sid}, testScope); err != nil {
		t.Fatal(err)
	}
	reg := toolregistry.New()
	if err := reg.RegisterBuiltin(&llmv1.ToolDefinition{Name: "set_status", ParametersSchemaJson: `{"type":"object"}`}, "llmd-core"); err != nil {
		t.Fatal(err)
	}
	srv := &LlmServer{Tools: reg, SessionRuntimes: mgr, TurnRegister: store.NewTurnRegister(db)}
	_, err := srv.RegisterSessionTool(ctx, &llmv1.RegisterSessionToolRequest{
		SessionId: sid,
		Tool:      &llmv1.ToolDefinition{Name: "set_status", ParametersSchemaJson: `{"type":"object"}`},
	})
	if err == nil || !strings.Contains(err.Error(), "set_status") || !strings.Contains(err.Error(), "llmd-core") {
		t.Fatalf("want error naming tool and owner, got %v", err)
	}
}
