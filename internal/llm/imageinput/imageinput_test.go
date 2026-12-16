package imageinput

import (
	"errors"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
)

func TestForKindCoversEveryKind(t *testing.T) {
	want := map[providerkind.Kind]Support{
		providerkind.Anthropic:    Yes,
		providerkind.Gemini:       Yes,
		providerkind.Ollama:       No,
		providerkind.CursorCLI:    No,
		providerkind.ClaudeCodeV2: No,
		providerkind.OpenAI:       Unknown,
		providerkind.OpenRouter:   Unknown,
		providerkind.Bedrock:      Unknown,
	}
	for _, k := range providerkind.All() {
		w, ok := want[k]
		if !ok {
			t.Fatalf("kind %s has no expected image support: add it here and to ForKind", k)
		}
		if got := ForKind(k); got != w {
			t.Errorf("ForKind(%s) = %s, want %s", k, got, w)
		}
	}
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name    string
		kind    providerkind.Kind
		o       Override
		want    Support
		wantSrc Source
	}{
		{"no override uses kind default", providerkind.OpenAI, Override{}, Unknown, SourceProviderDefault},
		{"learned no", providerkind.OpenAI, Override{No, SourceLearned}, No, SourceLearned},
		{"user yes", providerkind.Bedrock, Override{Yes, SourceUser}, Yes, SourceUser},
		{"user no beats yes default", providerkind.Anthropic, Override{No, SourceUser}, No, SourceUser},
		{"kind that cannot send images ignores yes", providerkind.Ollama, Override{Yes, SourceUser}, No, SourceProviderDefault},
	}
	for _, c := range cases {
		got, src := Resolve(c.kind, c.o)
		if got != c.want || src != c.wantSrc {
			t.Errorf("%s: got %s/%d, want %s/%d", c.name, got, src, c.want, c.wantSrc)
		}
	}
}

func TestStripImages(t *testing.T) {
	img := &llmv1.Message{Role: "tool", Content: "read it", Images: []*llmv1.ImagePart{{}, {}}}
	plain := &llmv1.Message{Role: "user", Content: "hi"}
	out := StripImages([]*llmv1.Message{plain, img})
	if out[0] != plain {
		t.Fatal("message without images should be shared")
	}
	if len(out[1].GetImages()) != 0 || len(img.GetImages()) != 2 {
		t.Fatal("images not stripped from copy, or original modified")
	}
	want := "read it\n" + Placeholder + "\n" + Placeholder
	if out[1].GetContent() != want {
		t.Fatalf("content = %q, want %q", out[1].GetContent(), want)
	}
	if HasImages(out) || !HasImages([]*llmv1.Message{img}) {
		t.Fatal("HasImages wrong")
	}
}

func TestSendingImageNow(t *testing.T) {
	u := &llmv1.Message{Role: "user", Images: []*llmv1.ImagePart{{}}}
	tool := &llmv1.Message{Role: "tool", Images: []*llmv1.ImagePart{{}}}
	if !SendingImageNow([]*llmv1.Message{u}) || SendingImageNow([]*llmv1.Message{u, tool}) || SendingImageNow(nil) {
		t.Fatal("SendingImageNow wrong")
	}
}

func TestIsImageRejection(t *testing.T) {
	for _, msg := range []string{
		"400: Invalid content type. image_url is only supported by certain models.",
		"this model does not support image input",
		"model is not multimodal",
	} {
		if !IsImageRejection(errors.New(msg)) {
			t.Errorf("not recognized: %q", msg)
		}
	}
	for _, msg := range []string{"429 rate limited", "context length exceeded"} {
		if IsImageRejection(errors.New(msg)) {
			t.Errorf("false positive: %q", msg)
		}
	}
	if IsImageRejection(nil) {
		t.Error("nil error")
	}
}
