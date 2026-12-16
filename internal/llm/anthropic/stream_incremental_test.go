package anthropicllm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// Regression: Messages API deltas are incremental. Chunks that already appeared earlier in the
// reply (" the", " cat", ",") must still be forwarded; deduplicating against the emitted text
// dropped them.
func TestChatStreamForwardsRepeatedIncrementalDeltas(t *testing.T) {
	thinking := []string{"The", " user", " asks", " about", " the", " cat", ".", " The", " cat", " is", " on", " the", " mat", "."}
	answer := []string{"The", " cat", " sat", " on", " the", " mat", ".", "\n\n", "The", " cat", " was", " on", " the", " mat", ",", " and", " the", " dog", " was", " on", " the", " rug", "."}

	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event string, v any) {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		send("message_start", map[string]any{"type": "message_start", "message": map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-haiku-4-5",
			"content": []any{}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 0},
		}})
		send("content_block_start", map[string]any{"type": "content_block_start", "index": 0,
			"content_block": map[string]any{"type": "thinking", "thinking": "", "signature": ""}})
		for _, tok := range thinking {
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": 0,
				"delta": map[string]any{"type": "thinking_delta", "thinking": tok}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 0})
		send("content_block_start", map[string]any{"type": "content_block_start", "index": 1,
			"content_block": map[string]any{"type": "text", "text": ""}})
		for _, tok := range answer {
			send("content_block_delta", map[string]any{"type": "content_block_delta", "index": 1,
				"delta": map[string]any{"type": "text_delta", "text": tok}})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", "index": 1})
		send("message_delta", map[string]any{"type": "message_delta",
			"delta": map[string]any{"stop_reason": "end_turn"}, "usage": map[string]any{"output_tokens": 10}})
		send("message_stop", map[string]any{"type": "message_stop"})
	})

	var gotText, gotThink strings.Builder
	var final *llmv1.AssistantReply
	err := c.ChatStream(context.Background(), []*llmv1.Message{{Role: "user", Content: "hi"}}, nil, toolsurface.ToolSet{}, func(f *llmv1.ConversationStreamFrame) error {
		if d := f.GetAssistantTextDelta(); d != nil {
			gotText.WriteString(d.GetDelta())
		}
		if d := f.GetAssistantThinkingDelta(); d != nil {
			gotThink.WriteString(d.GetDelta())
		}
		if sc := f.GetStreamComplete(); sc != nil {
			final = sc
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	wantText := strings.Join(answer, "")
	wantThink := strings.Join(thinking, "")
	if gotText.String() != wantText {
		t.Errorf("streamed text\n got %q\nwant %q", gotText.String(), wantText)
	}
	if gotThink.String() != wantThink {
		t.Errorf("streamed thinking\n got %q\nwant %q", gotThink.String(), wantThink)
	}
	if final == nil {
		t.Fatal("no StreamComplete frame")
	}
	if final.GetContent() != wantText {
		t.Errorf("final content\n got %q\nwant %q", final.GetContent(), wantText)
	}
	if final.GetThinkingContent() != wantThink {
		t.Errorf("final thinking\n got %q\nwant %q", final.GetThinkingContent(), wantThink)
	}
}
