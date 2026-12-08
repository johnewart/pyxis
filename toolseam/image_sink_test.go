package toolseam

import (
	"context"
	"encoding/json"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestRunInlineBuiltin_ImagesGoToSink(t *testing.T) {
	h := NewHandlers()
	img := &llmv1.ImagePart{MimeType: "image/png", Data: []byte("x")}
	if err := h.Register("pic", func(context.Context, json.RawMessage, Invocation) (Result, error) {
		return Result{Content: "ok", Images: []*llmv1.ImagePart{img}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	sink := &ImageSink{}
	_, ok, msg := RunInlineBuiltin(WithImageSink(context.Background(), sink), "pic", h, Invocation{})
	if !ok {
		t.Fatalf("failed: %s", msg)
	}
	if got := sink.Images(); len(got) != 1 || got[0] != img {
		t.Fatalf("sink images = %v", got)
	}
	// No sink in context must not panic.
	if _, ok, _ := RunInlineBuiltin(context.Background(), "pic", h, Invocation{}); !ok {
		t.Fatal("call without sink failed")
	}
}
