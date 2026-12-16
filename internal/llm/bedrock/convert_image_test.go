package bedrockllm

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func testPNG() *llmv1.ImagePart {
	return &llmv1.ImagePart{MimeType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
}

func hasImage(blocks []types.ContentBlock) bool {
	for _, b := range blocks {
		if _, ok := b.(*types.ContentBlockMemberImage); ok {
			return true
		}
	}
	return false
}

func TestProtoToBedrockMessages_userImage(t *testing.T) {
	_, out, err := ProtoToBedrockMessages([]*llmv1.Message{
		{Role: "user", Content: "look", Images: []*llmv1.ImagePart{testPNG()}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || !hasImage(out[0].Content) {
		t.Fatalf("no image block: %+v", out)
	}
}

func TestProtoToBedrockMessages_toolImage(t *testing.T) {
	_, out, err := ProtoToBedrockMessages([]*llmv1.Message{
		{Role: "user", Content: "go"},
		{Role: "assistant", ToolCalls: []*llmv1.ToolCall{{Id: "t1", Name: "read_image", ArgumentsJson: "{}"}}},
		{Role: "tool", ToolCallId: "t1", Content: "{}", Images: []*llmv1.ImagePart{testPNG()}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !hasImage(out[len(out)-1].Content) {
		t.Fatalf("tool image not sent: %+v", out)
	}
}

func TestBedrockImageFormat_unsupported(t *testing.T) {
	if _, err := bedrockImageFormat("image/bmp"); err == nil {
		t.Fatal("expected error")
	}
}
