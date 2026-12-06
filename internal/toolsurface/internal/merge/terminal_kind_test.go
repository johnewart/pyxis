package merge

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
)

func TestTerminalKindSurvivesHelpersAndStorage(t *testing.T) {
	defs := []*llmv1.ToolDefinition{
		{Name: "a", TerminalKind: llmv1.TerminalKind_TERMINAL_KIND_ALWAYS},
		{Name: "b", TerminalKind: llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY},
		{Name: "c"},
	}
	want := map[string]llmv1.TerminalKind{
		"a": llmv1.TerminalKind_TERMINAL_KIND_ALWAYS,
		"b": llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY,
		"c": llmv1.TerminalKind_TERMINAL_KIND_NEVER,
	}
	check := func(label string, got []*llmv1.ToolDefinition) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %d defs", label, len(got))
		}
		for _, d := range got {
			if d.GetTerminalKind() != want[d.GetName()] {
				t.Errorf("%s: %s kind = %v", label, d.GetName(), d.GetTerminalKind())
			}
		}
	}
	check("merge", MergeDefinitions(defs, nil))
	check("strip", StripForProvider(defs))
	check("redact", RedactSecretsForList(defs))

	stored := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		b, err := proto.Marshal(d)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		out := &llmv1.ToolDefinition{}
		if err := proto.Unmarshal(b, out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		stored = append(stored, out)
	}
	check("stored", stored)

	// Old-schema definition: bytes written without the field read as NEVER.
	old, err := proto.Marshal(&llmv1.ToolDefinition{Name: "old"})
	if err != nil {
		t.Fatalf("marshal old: %v", err)
	}
	got := &llmv1.ToolDefinition{}
	if err := proto.Unmarshal(old, got); err != nil {
		t.Fatalf("unmarshal old: %v", err)
	}
	if got.GetTerminalKind() != llmv1.TerminalKind_TERMINAL_KIND_NEVER {
		t.Errorf("old definition kind = %v", got.GetTerminalKind())
	}
}
