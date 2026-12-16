package bedrockllm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// Regression: ConverseStream deltas are incremental. Chunks that already appeared earlier in the
// reply (" the", " cat", ",") must still be forwarded; deduplicating against the emitted text
// dropped them.
func TestChatStreamForwardsRepeatedIncrementalDeltas(t *testing.T) {
	thinking := []string{"The", " user", " asks", " about", " the", " cat", ".", " The", " cat", " is", " on", " the", " mat", "."}
	answer := []string{"The", " cat", " sat", " on", " the", " mat", ".", "\n\n", "The", " cat", " was", " on", " the", " mat", ",", " and", " the", " dog", " was", " on", " the", " rug", "."}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		enc := eventstream.NewEncoder()
		send := func(eventType string, v any) {
			b, _ := json.Marshal(v)
			if err := enc.Encode(w, eventstream.Message{
				Headers: eventstream.Headers{
					{Name: ":message-type", Value: eventstream.StringValue("event")},
					{Name: ":event-type", Value: eventstream.StringValue(eventType)},
					{Name: ":content-type", Value: eventstream.StringValue("application/json")},
				},
				Payload: b,
			}); err != nil {
				t.Errorf("encode %s: %v", eventType, err)
			}
		}
		send("messageStart", map[string]any{"role": "assistant"})
		for _, tok := range thinking {
			send("contentBlockDelta", map[string]any{"contentBlockIndex": 0,
				"delta": map[string]any{"reasoningContent": map[string]any{"text": tok}}})
		}
		send("contentBlockStop", map[string]any{"contentBlockIndex": 0})
		for _, tok := range answer {
			send("contentBlockDelta", map[string]any{"contentBlockIndex": 1,
				"delta": map[string]any{"text": tok}})
		}
		send("contentBlockStop", map[string]any{"contentBlockIndex": 1})
		send("messageStop", map[string]any{"stopReason": "end_turn"})
	}))
	defer srv.Close()

	c := &Client{
		rt: bedrockruntime.New(bedrockruntime.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String(srv.URL),
			Credentials:  credentials.NewStaticCredentialsProvider("AKID", "SECRET", ""),
		}),
		defModel: "test-model",
		maxTok:   256,
	}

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
