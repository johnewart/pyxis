package geminillm

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func testPNG() *llmv1.ImagePart {
	return &llmv1.ImagePart{MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
}

func TestProtoMessagesToGemini_userImage(t *testing.T) {
	_, contents, err := ProtoMessagesToGemini([]*llmv1.Message{
		{Role: "user", Content: "look", Images: []*llmv1.ImagePart{testPNG()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) != 1 || contents[0].Parts[0].InlineData == nil {
		t.Fatalf("no inline image: %+v", contents)
	}
}

func TestProtoMessagesToGemini_toolImage(t *testing.T) {
	_, contents, err := ProtoMessagesToGemini([]*llmv1.Message{
		{Role: "user", Content: "go"},
		{Role: "assistant", ToolCalls: []*llmv1.ToolCall{{Id: "t1", Name: "read_image", ArgumentsJson: "{}"}}},
		{Role: "tool", ToolCallId: "t1", Content: "{}", Images: []*llmv1.ImagePart{testPNG()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	parts := contents[len(contents)-1].Parts
	if len(parts) != 2 || parts[0].FunctionResponse == nil || parts[1].InlineData == nil {
		t.Fatalf("tool image not sent: %+v", parts)
	}
}
