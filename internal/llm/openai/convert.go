package openaillm

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common/assistanttext"
	"github.com/johnewart/pyxis/internal/llm/common/memctx"
	"github.com/sashabaranov/go-openai"
)

// ProtoToOpenAIMessages maps gRPC messages to OpenAI chat completion messages (system/user/assistant/tool).
func ProtoToOpenAIMessages(messages []*llmv1.Message) ([]openai.ChatCompletionMessage, error) {
	var out []openai.ChatCompletionMessage
	var pending []openai.ChatMessagePart
	flush := func() {
		if len(pending) > 0 {
			out = append(out, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, MultiContent: pending})
			pending = nil
		}
	}
	for _, m := range messages {
		if m == nil {
			continue
		}
		if m.GetRole() != "tool" {
			flush()
		}
		switch m.GetRole() {
		case "system":
			if strings.TrimSpace(m.GetContent()) == "" {
				continue
			}
			out = append(out, openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleSystem,
				Content: m.GetContent(),
			})
		case "user":
			if strings.TrimSpace(m.GetContent()) == "" && len(m.GetImages()) == 0 {
				continue
			}
			if len(m.GetImages()) > 0 {
				var parts []openai.ChatMessagePart
				if strings.TrimSpace(m.GetContent()) != "" {
					parts = append(parts, openai.ChatMessagePart{Type: openai.ChatMessagePartTypeText, Text: m.GetContent()})
				}
				for _, im := range m.GetImages() {
					if im == nil || len(im.GetData()) == 0 {
						continue
					}
					parts = append(parts, openai.ChatMessagePart{
						Type: openai.ChatMessagePartTypeImageURL,
						ImageURL: &openai.ChatMessageImageURL{
							URL: "data:" + im.GetMimeType() + ";base64," + base64.StdEncoding.EncodeToString(im.GetData()),
						},
					})
				}
				out = append(out, openai.ChatCompletionMessage{
					Role:         openai.ChatMessageRoleUser,
					MultiContent: parts,
				})
				continue
			}
			out = append(out, openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleUser,
				Content: m.GetContent(),
			})
		case "assistant":
			if len(m.GetToolCalls()) > 0 {
				var tcalls []openai.ToolCall
				for _, tc := range m.GetToolCalls() {
					if tc == nil {
						continue
					}
					if tc.GetId() == "" || tc.GetName() == "" {
						return nil, fmt.Errorf("assistant tool call missing id or name")
					}
					args := strings.TrimSpace(tc.GetArgumentsJson())
					if args == "" {
						args = "{}"
					}
					tcalls = append(tcalls, openai.ToolCall{
						ID:   tc.GetId(),
						Type: openai.ToolTypeFunction,
						Function: openai.FunctionCall{
							Name:      tc.GetName(),
							Arguments: args,
						},
					})
				}
				assist := openai.ChatCompletionMessage{
					Role:      openai.ChatMessageRoleAssistant,
					Content:   m.GetContent(),
					ToolCalls: tcalls,
				}
				if strings.TrimSpace(m.GetThinkingContent()) != "" {
					assist.ReasoningContent = m.GetThinkingContent()
				}
				out = append(out, assist)
				continue
			}
			if strings.TrimSpace(m.GetContent()) == "" && strings.TrimSpace(m.GetThinkingContent()) == "" {
				continue
			}
			assist := openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleAssistant,
				Content: m.GetContent(),
			}
			if strings.TrimSpace(m.GetThinkingContent()) != "" {
				assist.ReasoningContent = m.GetThinkingContent()
			}
			out = append(out, assist)
		case "tool":
			if strings.TrimSpace(m.GetContent()) == "" {
				continue
			}
			out = append(out, openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleTool,
				Content:    m.GetContent(),
				ToolCallID: m.GetToolCallId(),
			})
			// OpenAI tool messages are text-only: send tool images in a user message after the tool results.
			for _, im := range m.GetImages() {
				if im == nil || len(im.GetData()) == 0 {
					continue
				}
				pending = append(pending, openai.ChatMessagePart{
					Type: openai.ChatMessagePartTypeImageURL,
					ImageURL: &openai.ChatMessageImageURL{
						URL: "data:" + im.GetMimeType() + ";base64," + base64.StdEncoding.EncodeToString(im.GetData()),
					},
				})
			}
		default:
			return nil, fmt.Errorf("unknown message role %q", m.GetRole())
		}
	}
	flush()
	if len(out) == 0 {
		return nil, fmt.Errorf("no messages to send after conversion")
	}
	return out, nil
}

func assistantReplyFromOpenAI(ctx context.Context, resp openai.ChatCompletionResponse) (*llmv1.AssistantReply, error) {
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("openai: empty choices")
	}
	msg := resp.Choices[0].Message
	var calls []*llmv1.ToolCall
	for _, tc := range msg.ToolCalls {
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		calls = append(calls, &llmv1.ToolCall{
			Id:            tc.ID,
			Name:          tc.Function.Name,
			ArgumentsJson: args,
		})
	}
	hook := memctx.AssistantMemoryHook(ctx)
	vis, think := assistanttext.ProcessUnary(msg.Content, msg.ReasoningContent, hook)
	return &llmv1.AssistantReply{
		Content:         vis,
		ThinkingContent: think,
		Id:              resp.ID,
		ToolCalls:       calls,
		FinishReason:    string(resp.Choices[0].FinishReason),
	}, nil
}
