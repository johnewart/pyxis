/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/embedprovider"
	embeddingv1 "github.com/johnewart/pyxis/gen/embedding/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// namedEmbedder is a host embedder that reports its model, the way the ONNX
// embedder does.
type namedEmbedder struct {
	id string
}

func (n namedEmbedder) ModelID() string { return n.id }

func (n namedEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

// A host embedder that names its model must be reported by that name, not by
// its Go type: a caller compares model_id to decide whether an index is
// reusable.
func TestEmbedReportsHostEmbedderModelID(t *testing.T) {
	client := serveEmbedding(t, &EmbeddingServer{Embedder: namedEmbedder{id: "all-MiniLM-L6-v2"}})

	resp, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{Texts: []string{"hello"}})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if got := resp.GetModelId(); got != "all-MiniLM-L6-v2" {
		t.Fatalf("model_id = %q, want %q", got, "all-MiniLM-L6-v2")
	}
}

// Asking the host embedder for a model it does not run is refused. Embedding
// with another model would return vectors that look fine and compare badly.
func TestEmbedRejectsModelTheHostEmbedderDoesNotRun(t *testing.T) {
	client := serveEmbedding(t, &EmbeddingServer{Embedder: namedEmbedder{id: "all-MiniLM-L6-v2"}})

	model := "text-embedding-3-small"
	_, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{Texts: []string{"hello"}, Model: &model})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Embed error = %v, want InvalidArgument", err)
	}
}

// A request naming a model embeds with THAT model on the provider backend, and
// the response says so.
func TestEmbedHonorsRequestedProviderModel(t *testing.T) {
	backend := fakeOllama(t, 8)
	src := &stubSource{cfg: &embedprovider.Config{
		ProviderID: "test-provider",
		Kind:       embedprovider.KindOllama,
		Ollama:     &embedprovider.Ollama{BaseURL: backend.URL, EmbedModel: "configured-model", Dimensions: 8},
	}}
	client := serveEmbedding(t, &EmbeddingServer{Providers: src, Embedder: embed.Hashing{}})

	providerID := "test-provider"
	model := "requested-model"
	resp, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{
		ProviderId: &providerID,
		Model:      &model,
		Texts:      []string{"hello"},
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if got := resp.GetModelId(); got != model {
		t.Fatalf("model_id = %q, want %q", got, model)
	}
}

// The embedder built for a provider is reused across requests rather than
// rebuilt per call, which is what made every Bedrock RPC reload AWS config.
func TestEmbedderIsCachedPerConfig(t *testing.T) {
	backend := fakeOllama(t, 8)
	cfg := &embedprovider.Config{
		ProviderID: "test-provider",
		Kind:       embedprovider.KindOllama,
		Ollama:     &embedprovider.Ollama{BaseURL: backend.URL, EmbedModel: "configured-model", Dimensions: 8},
	}
	s := &EmbeddingServer{Providers: &stubSource{cfg: cfg}}

	first, err := s.embedderFor("tenant-1", cfg)
	if err != nil {
		t.Fatalf("embedderFor: %v", err)
	}
	second, err := s.embedderFor("tenant-1", cfg)
	if err != nil {
		t.Fatalf("embedderFor: %v", err)
	}
	if first != second {
		t.Fatalf("embedderFor built a second embedder for the same config")
	}

	changed := withEmbedModel(cfg, "another-model")
	third, err := s.embedderFor("tenant-1", changed)
	if err != nil {
		t.Fatalf("embedderFor: %v", err)
	}
	if third == first {
		t.Fatalf("a changed config reused the embedder built for the old one")
	}
}

// A request that names a different model must not inherit the registered
// model's width: a second model of another width would otherwise fail the
// embedder's width check.
func TestWithEmbedModelClearsDimensionsForADifferentModel(t *testing.T) {
	cfg := &embedprovider.Config{
		ProviderID: "test-provider",
		Kind:       embedprovider.KindOllama,
		Ollama:     &embedprovider.Ollama{BaseURL: "http://example.invalid", EmbedModel: "configured-model", Dimensions: 768},
	}

	other := withEmbedModel(cfg, "wider-model")
	if other.Ollama.EmbedModel != "wider-model" {
		t.Fatalf("EmbedModel = %q, want wider-model", other.Ollama.EmbedModel)
	}
	if other.Ollama.Dimensions != 0 {
		t.Fatalf("Dimensions = %d, want 0 for a different model", other.Ollama.Dimensions)
	}

	same := withEmbedModel(cfg, "configured-model")
	if same.Ollama.Dimensions != 768 {
		t.Fatalf("Dimensions = %d, want the registered 768 for the same model", same.Ollama.Dimensions)
	}
	if cfg.Ollama.Dimensions != 768 {
		t.Fatalf("withEmbedModel mutated the caller's config")
	}
}
