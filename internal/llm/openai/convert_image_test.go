package openaillm

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func testPNG() *llmv1.ImagePart {
	return &llmv1.ImagePart{MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
}

func TestProtoToOpenAIMessages_userImage(t *testing.T) {
	out, err := ProtoToOpenAIMessages([]*llmv1.Message{
		{Role: "user", Content: "look", Images: []*llmv1.ImagePart{testPNG()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || len(out[0].MultiContent) != 2 || out[0].MultiContent[1].ImageURL == nil {
		t.Fatalf("unexpected: %+v", out)
	}
}

func TestProtoToOpenAIMessages_toolImage(t *testing.T) {
	out, err := ProtoToOpenAIMessages([]*llmv1.Message{
		{Role: "user", Content: "go"},
		{Role: "assistant", ToolCalls: []*llmv1.ToolCall{{Id: "t1", Name: "read_image"}}},
		{Role: "tool", ToolCallId: "t1", Content: "{}", Images: []*llmv1.ImagePart{testPNG()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	last := out[len(out)-1]
	if last.Role != "user" || len(last.MultiContent) != 1 || last.MultiContent[0].ImageURL == nil {
		t.Fatalf("tool image not sent: %+v", out)
	}
}
