package server

import (
	"context"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/imageinput"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func catalogImageInput(t *testing.T, s *LlmServer, ctx context.Context, model string) (llmv1.ModelImageInput, llmv1.ModelCapabilitySource) {
	t.Helper()
	resp, err := s.ListLlmCatalogModels(ctx, &llmv1.ListLlmCatalogModelsRequest{})
	if err != nil {
		t.Fatalf("ListLlmCatalogModels: %v", err)
	}
	for _, m := range resp.GetModels() {
		if m.GetModelId() == model {
			return m.GetImageInput(), m.GetImageInputSource()
		}
	}
	t.Fatalf("model %q not in catalog", model)
	return 0, 0
}

func TestSetLlmModelCapabilities_OverridesAndResets(t *testing.T) {
	ctx := testScope.IncomingContext(context.Background())
	s, db := newTestLlmServerWithModelCache(t)
	s.ModelCapabilities = store.NewLlmModelCapabilityRepo(db)
	registerTestAnthropic(t, s, "claude")
	seedCatalog(t, db, "claude", time.Now(), store.ProviderModel{ModelKey: "sonnet"})

	if in, src := catalogImageInput(t, s, ctx, "sonnet"); in != llmv1.ModelImageInput_MODEL_IMAGE_INPUT_YES ||
		src != llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_PROVIDER_DEFAULT {
		t.Fatalf("default = %v/%v", in, src)
	}

	resp, err := s.SetLlmModelCapabilities(ctx, &llmv1.SetLlmModelCapabilitiesRequest{
		ProviderId: "claude", ModelId: "sonnet", ImageInput: llmv1.ModelImageInput_MODEL_IMAGE_INPUT_NO,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetModel().GetImageInput() != llmv1.ModelImageInput_MODEL_IMAGE_INPUT_NO {
		t.Fatalf("response = %+v", resp.GetModel())
	}
	if in, src := catalogImageInput(t, s, ctx, "sonnet"); in != llmv1.ModelImageInput_MODEL_IMAGE_INPUT_NO ||
		src != llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_USER {
		t.Fatalf("after set = %v/%v", in, src)
	}
	// The turn reads the same answer.
	if sup, _ := s.modelImageInput(ctx, testScope, providerkind.Anthropic, "claude", "sonnet"); sup != imageinput.No {
		t.Fatalf("modelImageInput = %s", sup)
	}

	if _, err := s.SetLlmModelCapabilities(ctx, &llmv1.SetLlmModelCapabilitiesRequest{ProviderId: "claude", ModelId: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	if in, src := catalogImageInput(t, s, ctx, "sonnet"); in != llmv1.ModelImageInput_MODEL_IMAGE_INPUT_YES ||
		src != llmv1.ModelCapabilitySource_MODEL_CAPABILITY_SOURCE_PROVIDER_DEFAULT {
		t.Fatalf("after reset = %v/%v", in, src)
	}

	_, err = s.SetLlmModelCapabilities(ctx, &llmv1.SetLlmModelCapabilitiesRequest{ProviderId: "nope", ModelId: "m"})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("unknown provider err = %v", err)
	}
}

func TestLearnNoImageInput_KeepsUserOverride(t *testing.T) {
	ctx := testScope.IncomingContext(context.Background())
	s, db := newTestLlmServerWithModelCache(t)
	s.ModelCapabilities = store.NewLlmModelCapabilityRepo(db)

	s.learnNoImageInput(ctx, testScope, "p", "m")
	if sup, src := s.modelImageInput(ctx, testScope, providerkind.OpenAI, "p", "m"); sup != imageinput.No || src != imageinput.SourceLearned {
		t.Fatalf("learned = %s/%d", sup, src)
	}
	if err := s.ModelCapabilities.SetImageInput(ctx, testScope, "p", "m", store.ImageInputYes); err != nil {
		t.Fatal(err)
	}
	s.learnNoImageInput(ctx, testScope, "p", "m")
	if sup, src := s.modelImageInput(ctx, testScope, providerkind.OpenAI, "p", "m"); sup != imageinput.Yes || src != imageinput.SourceUser {
		t.Fatalf("user override replaced by learning: %s/%d", sup, src)
	}
}
