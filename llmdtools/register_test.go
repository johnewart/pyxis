package llmdtools

import (
	"context"
	"encoding/json"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolregistry"
	"github.com/johnewart/pyxis/toolseam"
)

type narfInput struct {
	Target string `json:"target" jsonschema_description:"What to narf."`
}

func narf(_ context.Context, in narfInput, _ toolseam.Invocation) (toolseam.Result, error) {
	return toolseam.Result{Content: "narfed " + in.Target}, nil
}

func TestRegisterGeneratesSchemaAndTypedHandler(t *testing.T) {
	reg := &toolregistry.Registry{}
	h := toolseam.NewHandlers()
	def := &llmv1.ToolDefinition{Name: "narf", Description: "Narf a thing."}
	if err := Register(reg, h, def, narf); err != nil {
		t.Fatal(err)
	}
	if def.GetParametersSchemaJson() != "" {
		t.Fatal("Register must not modify the caller's definition")
	}
	got, ok := reg.Get("narf")
	if !ok {
		t.Fatal("definition not registered")
	}
	var s struct {
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal([]byte(got.GetParametersSchemaJson()), &s); err != nil {
		t.Fatal(err)
	}
	if s.Properties["target"]["description"] != "What to narf." || len(s.Required) != 1 || s.Required[0] != "target" {
		t.Fatalf("schema: %s", got.GetParametersSchemaJson())
	}
	if got.GetInlineBuiltin() == nil {
		t.Fatal("want an inline builtin execution binding by default")
	}
	fn, ok := h.Lookup("narf")
	if !ok {
		t.Fatal("handler not registered")
	}
	res, err := fn(context.Background(), json.RawMessage(`{"target":"brain"}`), toolseam.Invocation{})
	if err != nil || res.Content != "narfed brain" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRegisterRefusesAHandWrittenSchema(t *testing.T) {
	def := &llmv1.ToolDefinition{Name: "narf", ParametersSchemaJson: `{"type":"object"}`}
	if err := Register(&toolregistry.Registry{}, toolseam.NewHandlers(), def, narf); err == nil {
		t.Fatal("want an error when parameters_schema_json is set")
	}
}
