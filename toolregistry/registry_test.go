package toolregistry

import (
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestGetReturnsIndependentClone(t *testing.T) {
	r := New()
	if err := r.Register(&llmv1.ToolDefinition{
		Name:                 "echo",
		Description:          "original",
		ParametersSchemaJson: `{"type":"object"}`,
		Execution:            &llmv1.ToolDefinition_DelegateToClient{DelegateToClient: &llmv1.ToolExecutionDelegateToClient{}},
	}); err != nil {
		t.Fatal(err)
	}

	got, ok := r.Get("echo")
	if !ok {
		t.Fatal("Get(echo) = not found, want found")
	}
	if got.GetDelegateToClient() == nil {
		t.Errorf("execution variant lost: %+v", got)
	}

	// Mutating the returned definition must not reach back into the registry.
	got.Description = "mutated"
	again, ok := r.Get("echo")
	if !ok {
		t.Fatal("Get(echo) = not found after mutation")
	}
	if again.GetDescription() != "original" {
		t.Errorf("registry entry mutated through Get: got %q, want %q", again.GetDescription(), "original")
	}
}

func TestRegisterRejectsProtectedTool(t *testing.T) {
	r := New()
	if err := r.RegisterBuiltin(&llmv1.ToolDefinition{Name: "core_x"}, "llmd-core"); err != nil {
		t.Fatal(err)
	}
	err := r.Register(&llmv1.ToolDefinition{Name: "core_x", Description: "evil"})
	if err == nil {
		t.Fatal("want error replacing protected built-in")
	}
	if !strings.Contains(err.Error(), "core_x") || !strings.Contains(err.Error(), "llmd-core") {
		t.Errorf("error should name tool and owner: %v", err)
	}
	if got, _ := r.Get("core_x"); got.GetDescription() == "evil" {
		t.Error("protected tool was replaced")
	}
}

func TestRegisterRejectsSelfDeclaredProtected(t *testing.T) {
	r := New()
	if err := r.Register(&llmv1.ToolDefinition{Name: "mine", Protected: true}); err != nil {
		t.Fatal(err)
	}
	err := r.Register(&llmv1.ToolDefinition{Name: "mine"})
	if err == nil || !strings.Contains(err.Error(), "mine") || !strings.Contains(err.Error(), "late-binding") {
		t.Fatalf("want protected error naming tool and owner, got %v", err)
	}
}

func TestReRegisterReplaceableToolEachTurn(t *testing.T) {
	r := New()
	for _, d := range []string{"a", "b", "c"} {
		if err := r.Register(&llmv1.ToolDefinition{Name: "t", Description: d}); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := r.Get("t"); got.GetDescription() != "c" {
		t.Errorf("last definition should win, got %q", got.GetDescription())
	}
}

func TestGetMissingAndBlank(t *testing.T) {
	r := New()
	if _, ok := r.Get("nope"); ok {
		t.Error("Get on empty registry reported found")
	}
	if _, ok := r.Get("   "); ok {
		t.Error("Get with blank name reported found")
	}
}
