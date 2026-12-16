/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embedders

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/johnewart/pyxis/embedprovider"
)

// Bedrock is covered by building and decoding one InvokeModel request rather
// than by calling AWS.
func TestBedrockRequestConstruction(t *testing.T) {
	cfg := &embedprovider.Bedrock{
		Region:     "us-east-1",
		EmbedModel: "amazon.titan-embed-text-v2:0",
		Dimensions: 4,
	}

	modelID, body, err := BedrockInvokeRequest(cfg, "alpha")
	if err != nil {
		t.Fatalf("BedrockInvokeRequest(alpha): %v", err)
	}
	if modelID != cfg.EmbedModel {
		t.Fatalf("modelId = %q, want %q", modelID, cfg.EmbedModel)
	}
	var got struct {
		InputText  string `json:"inputText"`
		Dimensions int    `json:"dimensions"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decoding request body %q: %v", string(body), err)
	}
	if got.InputText != "alpha" {
		t.Fatalf("inputText = %q, want alpha", got.InputText)
	}
	if got.Dimensions != cfg.Dimensions {
		t.Fatalf("dimensions = %d, want %d", got.Dimensions, cfg.Dimensions)
	}

	vec, err := BedrockDecodeEmbedding([]byte(`{"embedding":[1,0,0,0]}`), cfg.Dimensions)
	if err != nil {
		t.Fatalf("BedrockDecodeEmbedding(width 4): %v", err)
	}
	if len(vec) != 4 {
		t.Fatalf("decoded vector width %d, want 4", len(vec))
	}

	if _, err := BedrockDecodeEmbedding([]byte(`{"embedding":[1,0,0]}`), cfg.Dimensions); err == nil {
		t.Fatalf("BedrockDecodeEmbedding accepted a 3-wide vector for a 4-dimension config")
	} else if !strings.Contains(err.Error(), "dimension") {
		t.Fatalf("error %q does not mention dimensions", err.Error())
	}
}
