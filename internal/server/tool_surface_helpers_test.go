package server

import (
	"context"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// mergedToolDefinitions reads the session's effective definitions from the
// tool surface (test-only view; production code never assembles tools here).
func (s *LlmServer) mergedToolDefinitions(ctx context.Context, agentID string) []*llmv1.ToolDefinition {
	return s.toolSurface().Metadata(ctx, s.surfaceRef(ctx, agentID))
}

// effectiveToolProvenance reads each effective tool's origin from the surface.
func (s *LlmServer) effectiveToolProvenance(ctx context.Context, agentID string) []toolsurface.Entry {
	return s.toolSurface().Provenance(ctx, s.surfaceRef(ctx, agentID))
}
