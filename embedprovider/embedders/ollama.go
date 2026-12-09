/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embedders

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/johnewart/pyxis/embedprovider"
)

// ollamaEmbedder embeds text with an Ollama server's /api/embed endpoint.
type ollamaEmbedder struct {
	providerID string
	baseURL    string
	model      string
	dimensions int
	client     *http.Client
}

func newOllama(providerID string, cfg *embedprovider.Ollama, client *http.Client) *ollamaEmbedder {
	if client == nil {
		client = http.DefaultClient
	}
	return &ollamaEmbedder{
		providerID: providerID,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		model:      cfg.EmbedModel,
		dimensions: cfg.Dimensions,
		client:     client,
	}
}

func (e *ollamaEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{Model: e.model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("embedders: provider %q encoding ollama request: %w", e.providerID, err)
	}
	var out struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := postJSON(ctx, e.client, e.providerID, e.baseURL+"/api/embed", nil, body, &out); err != nil {
		return nil, err
	}
	if len(out.Embeddings) != len(texts) {
		return nil, fmt.Errorf("embedders: provider %q returned %d vectors for %d texts",
			e.providerID, len(out.Embeddings), len(texts))
	}
	for i, vec := range out.Embeddings {
		if err := checkWidth(e.providerID, e.dimensions, i, vec); err != nil {
			return nil, err
		}
	}
	return out.Embeddings, nil
}

// postJSON sends body to url and decodes a JSON response into out. It is
// shared by the HTTP embedders so status handling and body closing are done
// the same way in both.
func postJSON(ctx context.Context, client *http.Client, providerID, url string, header http.Header, body []byte, out any) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("embedders: provider %q building request to %s: %w", providerID, url, err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("embedders: provider %q requesting %s: %w", providerID, url, err)
	}
	defer func() {
		if cerr := resp.Body.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("embedders: provider %q reading response from %s: %w", providerID, url, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("embedders: provider %q got status %d from %s: %s",
			providerID, resp.StatusCode, url, strings.TrimSpace(string(payload)))
	}
	if err := json.Unmarshal(payload, out); err != nil {
		return fmt.Errorf("embedders: provider %q decoding response from %s: %w", providerID, url, err)
	}
	return nil
}
