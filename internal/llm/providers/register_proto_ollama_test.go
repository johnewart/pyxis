package providers

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestOllama_numCtxRegisterUpdateAndRead(t *testing.T) {
	base, model := "http://127.0.0.1:11434", "qwen3:14b"
	n := int32(16384)
	cfgMsg := &llmv1.OllamaLlmConfig{BaseUrl: &base, DefaultModel: &model, NumCtx: &n}

	cfg, err := BuildProviderConfigFromRequest(&llmv1.RegisterLlmProviderRequest{
		ProviderId: "local",
		Type:       llmv1.LlmProviderType_LLM_PROVIDER_TYPE_OLLAMA,
		Config:     &llmv1.RegisterLlmProviderRequest_Ollama{Ollama: cfgMsg},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ollama == nil || cfg.Ollama.NumCtx != 16384 {
		t.Fatalf("register row = %+v", cfg.Ollama)
	}

	upd, err := BuildProviderConfigFromUpdateRequest(&llmv1.UpdateLlmProviderConfigRequest{
		ProviderId: "local",
		Type:       llmv1.LlmProviderType_LLM_PROVIDER_TYPE_OLLAMA,
		Config:     &llmv1.UpdateLlmProviderConfigRequest_Ollama{Ollama: cfgMsg},
	})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Ollama == nil || upd.Ollama.NumCtx != 16384 {
		t.Fatalf("update row = %+v", upd.Ollama)
	}

	resp, err := BuildGetLlmProviderConfigResponse(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetOllama().GetNumCtx(); got != 16384 {
		t.Fatalf("read num_ctx = %d, want 16384", got)
	}
}
