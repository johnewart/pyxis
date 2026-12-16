package openaillm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// Regression: llama-server (and other Chat Completions servers) stream one token per delta.
// Tokens that already appeared earlier in the reply (" the", ",", " on", "\n") must still be
// forwarded; deduplicating against the emitted text dropped them.
func TestChatStreamForwardsRepeatedIncrementalTokens(t *testing.T) {
	thinking := []string{"The", " user", " asks", " about", " the", " cat", ".", " The", " cat", " is", " on", " the", " mat", "."}
	answer := []string{"The", " cat", " sat", " on", " the", " mat", ".", "\n\n", "The", " cat", " was", " on", " the", " mat", ",", " and", " the", " dog", " was", " on", " the", " rug", "."}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		write := func(delta map[string]any) {
			b, _ := json.Marshal(map[string]any{
				"id":      "c1",
				"model":   "llama",
				"choices": []any{map[string]any{"index": 0, "delta": delta}},
			})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		for _, tok := range thinking {
			write(map[string]any{"reasoning_content": tok})
		}
		for _, tok := range answer {
			write(map[string]any{"content": tok})
		}
		fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := New("k", srv.URL, "llama", 0)
	var gotText, gotThink strings.Builder
	var final *llmv1.ConversationStreamFrame
	err := c.ChatStream(context.Background(), []*llmv1.Message{{Role: "user", Content: "hi"}}, nil, toolsurface.ToolSet{}, func(f *llmv1.ConversationStreamFrame) error {
		if d := f.GetAssistantTextDelta(); d != nil {
			gotText.WriteString(d.GetDelta())
		}
		if d := f.GetAssistantThinkingDelta(); d != nil {
			gotThink.WriteString(d.GetDelta())
		}
		if f.GetStreamComplete() != nil {
			final = f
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
	if got := final.GetStreamComplete().GetContent(); got != wantText {
		t.Errorf("final content\n got %q\nwant %q", got, wantText)
	}
}
