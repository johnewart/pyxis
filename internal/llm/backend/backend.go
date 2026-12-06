package backend

import (
	"context"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// Backend is the LLM surface exposed over gRPC (implemented by provider clients).
//
// tools is the opaque set the provider is offered. Backends read definitions
// from it (ProviderDefinitions, Names, Has) but cannot build or extend one;
// only internal/toolsurface produces a ToolSet.
type Backend interface {
	Chat(ctx context.Context, messages []*llmv1.Message, opt *llmv1.CallOptions, tools toolsurface.ToolSet) (*llmv1.AssistantReply, error)
	Generate(ctx context.Context, systemPrompt, prompt string, opt *llmv1.CallOptions, tools toolsurface.ToolSet) (*llmv1.AssistantReply, error)
	ChatStream(ctx context.Context, messages []*llmv1.Message, opt *llmv1.CallOptions, tools toolsurface.ToolSet, emit func(*llmv1.ConversationStreamFrame) error) error
}
