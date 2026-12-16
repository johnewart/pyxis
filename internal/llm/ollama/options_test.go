package ollamallm

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestBuildOptions_NumCtxFromProviderConfig(t *testing.T) {
	c := New("", "llama3", 1024).WithNumCtx(16384)
	o := c.buildOptions(nil)
	if got := o["num_ctx"]; got != 16384 {
		t.Fatalf("num_ctx = %v, want 16384", got)
	}
}

func TestBuildOptions_NoNumCtxWhenUnset(t *testing.T) {
	c := New("", "llama3", 1024)
	if _, ok := c.buildOptions(nil)["num_ctx"]; ok {
		t.Fatal("num_ctx sent although unset; Ollama's default should apply")
	}
	if _, ok := c.WithNumCtx(-5).buildOptions(nil)["num_ctx"]; ok {
		t.Fatal("negative num_ctx should be treated as unset")
	}
}

// Regression: CallOptions.top_k was accepted but never sent to Ollama.
func TestBuildOptions_TopKIsSent(t *testing.T) {
	k := int64(40)
	o := New("", "llama3", 1024).buildOptions(&llmv1.CallOptions{TopK: &k})
	if got := o["top_k"]; got != int64(40) {
		t.Fatalf("top_k = %v, want 40", got)
	}
}
