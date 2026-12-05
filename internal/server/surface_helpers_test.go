package server

import (
	"context"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// mergedToolsStream returns what a ChatStream round for agentID offers the
// provider, read through the tool surface (test-only convenience).
func (s *LlmServer) mergedToolsStream(ctx context.Context, agentID string, readOnly bool) func() []*llmv1.ToolDefinition {
	return func() []*llmv1.ToolDefinition {
		turn, err := s.toolSurface().BeginTurn(s.surfaceRef(ctx, agentID), toolsurface.TurnOptions{ReadOnly: readOnly})
		if err != nil {
			panic(err)
		}
		defer turn.End()
		return turn.ForRound(ctx, toolsurface.RoundInfo{}).ProviderDefinitions()
	}
}
