package common

import (
	"encoding/json"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

const testSchema = `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`

func TestSubmitResultTool(t *testing.T) {
	d, err := SubmitResultTool(&llmv1.ResultSpec{JsonSchema: testSchema, Name: "Thing"})
	if err != nil {
		t.Fatal(err)
	}
	if d.GetName() != SubmitResultToolName || d.GetParametersSchemaJson() != testSchema {
		t.Fatalf("bad def: %v", d)
	}
	if _, err := SubmitResultTool(&llmv1.ResultSpec{JsonSchema: "{"}); err == nil {
		t.Fatal("want error for bad schema")
	}
}

func TestValidateAgainstSchema(t *testing.T) {
	s := json.RawMessage(testSchema)
	if errs := ValidateAgainstSchema(s, `{"n":1}`); len(errs) != 0 {
		t.Fatalf("unexpected: %v", errs)
	}
	if errs := ValidateAgainstSchema(s, `{"n":"x"}`); len(errs) == 0 {
		t.Fatal("want errors")
	}
	if errs := ValidateAgainstSchema(s, `{}`); len(errs) == 0 {
		t.Fatal("want errors for missing required")
	}
	if errs := ValidateAgainstSchema(s, `not json`); len(errs) == 0 {
		t.Fatal("want errors for bad json")
	}
}

func TestEffectiveMaxCorrections(t *testing.T) {
	if EffectiveMaxCorrections(&llmv1.ResultSpec{}) != 3 || EffectiveMaxCorrections(&llmv1.ResultSpec{MaxCorrections: 5}) != 5 {
		t.Fatal("bad defaults")
	}
}
