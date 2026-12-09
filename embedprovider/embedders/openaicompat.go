/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embedders

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/johnewart/pyxis/embedprovider"
)

// openAICompatEmbedder embeds text with any OpenAI-compatible /v1/embeddings
// endpoint.
type openAICompatEmbedder struct {
	providerID string
	baseURL    string
	apiKey     string
	model      string
	dimensions int
	client     *http.Client
}

func newOpenAICompat(providerID string, cfg *embedprovider.OpenAICompat, client *http.Client) *openAICompatEmbedder {
	if client == nil {
		client = http.DefaultClient
	}
	return &openAICompatEmbedder{
		providerID: providerID,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:     cfg.APIKey,
		model:      cfg.EmbedModel,
		dimensions: cfg.Dimensions,
		client:     client,
	}
}

func (e *openAICompatEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{Model: e.model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("embedders: provider %q encoding embeddings request: %w", e.providerID, err)
	}
	header := http.Header{}
	if e.apiKey != "" {
		header.Set("Authorization", "Bearer "+e.apiKey)
	}
	var out struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := postJSON(ctx, e.client, e.providerID, e.baseURL+"/v1/embeddings", header, body, &out); err != nil {
		return nil, err
	}
	if len(out.Data) != len(texts) {
		return nil, fmt.Errorf("embedders: provider %q returned %d vectors for %d texts",
			e.providerID, len(out.Data), len(texts))
	}
	vecs := make([][]float32, len(texts))
	for _, d := range out.Data {
		if d.Index < 0 || d.Index >= len(texts) {
			return nil, fmt.Errorf("embedders: provider %q returned vector index %d outside the %d texts sent",
				e.providerID, d.Index, len(texts))
		}
		if vecs[d.Index] != nil {
			return nil, fmt.Errorf("embedders: provider %q returned vector index %d twice", e.providerID, d.Index)
		}
		if err := checkWidth(e.providerID, e.dimensions, d.Index, d.Embedding); err != nil {
			return nil, err
		}
		vecs[d.Index] = d.Embedding
	}
	for i, v := range vecs {
		if v == nil {
			return nil, fmt.Errorf("embedders: provider %q returned no vector for text %d", e.providerID, i)
		}
	}
	return vecs, nil
}
