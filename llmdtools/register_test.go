package llmdtools

import (
	"context"
	"encoding/json"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolregistry"
	"github.com/johnewart/pyxis/toolseam"
)

func setStatus(_ context.Context, in *llmv1.SetStatusArgs, _ toolseam.Invocation) (toolseam.Result, error) {
	return toolseam.Result{Content: "status " + in.GetDescription()}, nil
}

func TestRegisterDeclaresTheMessageAndGeneratesItsSchema(t *testing.T) {
	reg := &toolregistry.Registry{}
	h := toolseam.NewHandlers()
	def := &llmv1.ToolDefinition{Name: "status", Description: "Set a status."}
	if err := Register(reg, h, def, setStatus); err != nil {
		t.Fatal(err)
	}
	if def.GetArgumentsMessage() != nil || def.GetParametersSchemaJson() != "" {
		t.Fatal("Register must not modify the caller's definition")
	}
	got, ok := reg.Get("status")
	if !ok {
		t.Fatal("definition not registered")
	}
	if got.GetArgumentsMessage().GetMessageName() != "llm.v1.SetStatusArgs" {
		t.Fatalf("arguments message: %v", got.GetArgumentsMessage())
	}
	var s struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal([]byte(got.GetParametersSchemaJson()), &s); err != nil {
		t.Fatal(err)
	}
	if s.Properties["description"] == nil || len(s.Required) != 1 || s.Required[0] != "description" {
		t.Fatalf("schema: %s", got.GetParametersSchemaJson())
	}
	if got.GetInlineBuiltin() == nil {
		t.Fatal("want an inline builtin execution binding by default")
	}
	fn, ok := h.Lookup("status")
	if !ok {
		t.Fatal("handler not registered")
	}
	res, err := fn(context.Background(), json.RawMessage(`{"description":"busy"}`), toolseam.Invocation{})
	if err != nil || res.Content != "status busy" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRegisterRefusesADeclaredSchema(t *testing.T) {
	for _, def := range []*llmv1.ToolDefinition{
		{Name: "a", ParametersSchemaJson: `{"type":"object"}`},
		{Name: "b", ArgumentsMessage: &llmv1.ToolArgumentsMessage{MessageName: "x"}},
	} {
		if err := Register(&toolregistry.Registry{}, toolseam.NewHandlers(), def, setStatus); err == nil {
			t.Errorf("%s: want an error", def.GetName())
		}
	}
}
