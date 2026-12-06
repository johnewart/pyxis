package merge

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestFilterDeclaredReadOnly(t *testing.T) {
	defs := []*llmv1.ToolDefinition{
		{Name: "a", ReadOnly: true},
		{Name: "b", Classification: llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY},
		{Name: "add_todo"},
		nil,
	}
	got := FilterDeclaredReadOnly(defs)
	if len(got) != 1 || got[0].GetName() != "a" {
		t.Fatalf("got %v, want only a", got)
	}
}
