package toolregistry

import (
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// A tool whose parameters schema is not a usable JSON Schema is refused at
// registration, through both entry points; an empty schema is still allowed.
func TestRegisterRefusesInvalidParametersSchema(t *testing.T) {
	r := New()
	for _, bad := range []string{`{"type":`, `{"type":"string"}`, `{"type":"object","required":"x"}`} {
		if err := r.Register(&llmv1.ToolDefinition{Name: "bad", ParametersSchemaJson: bad}); err == nil {
			t.Errorf("Register %s: want an error", bad)
		}
		if err := r.RegisterBuiltin(&llmv1.ToolDefinition{Name: "bad_builtin", ParametersSchemaJson: bad}, "test"); err == nil {
			t.Errorf("RegisterBuiltin %s: want an error", bad)
		}
	}
	if _, ok := r.Get("bad"); ok {
		t.Fatal("refused tool was registered")
	}
	if err := r.Register(&llmv1.ToolDefinition{Name: "no_args"}); err != nil {
		t.Fatalf("empty schema must be allowed: %v", err)
	}
}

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
