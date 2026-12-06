package toolsurface

import (
	"context"
	"errors"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

type mutRegistry struct{ defs *[]*llmv1.ToolDefinition }

func (m mutRegistry) Snapshot() []*llmv1.ToolDefinition {
	return append([]*llmv1.ToolDefinition(nil), *m.defs...)
}

func TestTurn_SnapshotIgnoresLaterRegistration(t *testing.T) {
	ctx := context.Background()
	q := llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY
	defs := []*llmv1.ToolDefinition{def("read_code", q)}
	s := New(Deps{Registry: mutRegistry{defs: &defs}, Dispatcher: &fakeDispatcher{}})
	turn, err := s.BeginTurn(ref, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	turn.ForRound(ctx, RoundInfo{})
	defs = append(defs, def("late_tool", q))
	_, err = s.Call(ctx, ref, ToolCall{Name: "late_tool"})
	if !errors.Is(err, ErrNotOffered) {
		t.Fatalf("want ErrNotOffered, got %v", err)
	}
	reg, off := turn.RoundSets()
	if reg.Has("late_tool") || off.Has("late_tool") {
		t.Fatal("late tool in first round sets")
	}
	turn.ForRound(ctx, RoundInfo{Index: 1})
	reg, off = turn.RoundSets()
	if !reg.Has("late_tool") || !off.Has("late_tool") {
		t.Fatal("late tool missing from next round sets")
	}
	if _, err := s.Call(ctx, ref, ToolCall{Name: "late_tool"}); err != nil {
		t.Fatal(err)
	}
}

func TestTurn_DisabledToolRegisteredNotOffered(t *testing.T) {
	ctx := context.Background()
	s, _ := testSurface(SessionState{Disabled: map[string]struct{}{"read_code": {}}}, true)
	turn, err := s.BeginTurn(ref, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	turn.ForRound(ctx, RoundInfo{})
	reg, off := turn.RoundSets()
	if !reg.Has("read_code") || off.Has("read_code") {
		t.Fatalf("registered=%v offered=%v", reg.Names(), off.Names())
	}
}
