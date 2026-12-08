package ollamallm

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestProtoToOllamaMessages_imageErrors(t *testing.T) {
	_, err := ProtoToOllamaMessages([]*llmv1.Message{
		{Role: "user", Content: "x", Images: []*llmv1.ImagePart{{MimeType: "image/png", Data: []byte{1}}}},
	})
	if err == nil {
		t.Fatal("expected error")
	}
}
