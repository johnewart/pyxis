package claudecodeclillm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common/roundhook"
)

// stoppedStream feeds one assistant line and then ends the stream without a
// result line, as happens when the round gate kills the CLI.
func stoppedStream(t *testing.T) (*streamJSONLineSource, chan struct{}) {
	t.Helper()
	asst, err := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []any{map[string]any{"type": "text", "text": "Submitting the findings."}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan streamJSONLine, 1)
	ch <- streamJSONLine{line: asst}
	close(ch)
	done := make(chan struct{})
	close(done)
	return newStreamJSONLineSource(ch), done
}

// Regression: when a terminal tool (submit_result) ended the turn, the round
// gate stopped the CLI before its result line and the stream was reported as
// "no result object in CLI stream", so every accepted pipeline step failed.
func TestConsumeStreamV2_StoppedByTerminalToolIsNormalEnd(t *testing.T) {
	for _, withEmit := range []bool{false, true} {
		turn, end := roundhook.Begin(func() {}, "sess-stopped")
		turn.Stop()
		ctx := roundhook.WithTurn(context.Background(), turn)
		src, done := stoppedStream(t)
		var emit func(*llmv1.ConversationStreamFrame) error
		if withEmit {
			emit = func(*llmv1.ConversationStreamFrame) error { return nil }
		}
		if _, err := (&V2Client{}).consumeStreamV2(ctx, src, done, emit, func() {}); err != nil {
			t.Fatalf("emit=%v: stopped turn reported as error: %v", withEmit, err)
		}
		end()
	}
}

func TestConsumeStreamV2_MissingResultWithoutStopStillFails(t *testing.T) {
	turn, end := roundhook.Begin(func() {}, "sess-not-stopped")
	defer end()
	ctx := roundhook.WithTurn(context.Background(), turn)
	src, done := stoppedStream(t)
	emit := func(*llmv1.ConversationStreamFrame) error { return nil }
	_, err := (&V2Client{}).consumeStreamV2(ctx, src, done, emit, func() {})
	if err == nil || !strings.Contains(err.Error(), "no result object") {
		t.Fatalf("err = %v, want no result object", err)
	}
}
