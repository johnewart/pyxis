package toolsurface

import (
	"context"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestNoImageToolsDropsImageTools(t *testing.T) {
	ctx := context.Background()
	q := llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY
	img := def("read_image", q)
	img.ReturnsImages = true
	reg := fakeRegistry{defs: []*llmv1.ToolDefinition{def("read_code", q), img}}
	s := New(Deps{Registry: reg, Runtimes: fakeRuntimes{ok: true}, Dispatcher: &fakeDispatcher{}})

	noImages := false
	turn, err := s.BeginTurn(ref, TurnOptions{NoImageTools: func() bool { return noImages }})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	if !turn.ForRound(ctx, RoundInfo{Index: 0}).Has("read_image") {
		t.Fatal("read_image missing for a model with image input")
	}
	// Learned mid-turn: the next round no longer offers it.
	noImages = true
	set := turn.ForRound(ctx, RoundInfo{Index: 1})
	if set.Has("read_image") {
		t.Fatal("read_image offered to a model with no image input")
	}
	if !set.Has("read_code") {
		t.Fatal("read_code lost along with image tools")
	}
}
