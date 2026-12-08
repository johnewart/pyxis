package anthropicllm

import (
	"encoding/json"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func testPNG() *llmv1.ImagePart {
	return &llmv1.ImagePart{MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
}

func TestProtoMessagesToParams_userImage(t *testing.T) {
	_, params, err := ProtoMessagesToParams([]*llmv1.Message{
		{Role: "user", Content: "look", Images: []*llmv1.ImagePart{testPNG()}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(params)
	if !strings.Contains(string(b), `"type":"image"`) {
		t.Fatalf("no image block: %s", b)
	}
}

func TestProtoMessagesToParams_toolImage(t *testing.T) {
	_, params, err := ProtoMessagesToParams([]*llmv1.Message{
		{Role: "user", Content: "go"},
		{Role: "assistant", ToolCalls: []*llmv1.ToolCall{{Id: "t1", Name: "read_image", ArgumentsJson: "{}"}}},
		{Role: "tool", ToolCallId: "t1", Content: "{}", Images: []*llmv1.ImagePart{testPNG()}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(params)
	if !strings.Contains(string(b), `"type":"image"`) || !strings.Contains(string(b), "tool_result") {
		t.Fatalf("missing image or tool_result: %s", b)
	}
}
