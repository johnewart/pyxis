/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embedders

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"

	"github.com/johnewart/pyxis/embedprovider"
)

// bedrockEmbedder embeds text with an AWS Bedrock Titan embedding model.
//
// Titan embedding models take one input text per InvokeModel call, so Embed
// loops over the texts, checking the caller's context between calls, and
// returns the vectors in input order.
type bedrockEmbedder struct {
	providerID string
	cfg        *embedprovider.Bedrock

	// mu guards client: one embedder is shared by concurrent RPCs.
	mu     sync.Mutex
	client *bedrockruntime.Client
}

func newBedrock(providerID string, cfg *embedprovider.Bedrock) *bedrockEmbedder {
	return &bedrockEmbedder{providerID: providerID, cfg: cfg}
}

// BedrockInvokeRequest builds the modelId and JSON body for one Bedrock
// InvokeModel embedding call. It is separate from the call itself so the
// request shape can be tested without reaching AWS.
func BedrockInvokeRequest(cfg *embedprovider.Bedrock, text string) (string, []byte, error) {
	if cfg == nil {
		return "", nil, fmt.Errorf("embedders: nil bedrock config")
	}
	body, err := json.Marshal(struct {
		InputText  string `json:"inputText"`
		Dimensions int    `json:"dimensions,omitempty"`
	}{InputText: text, Dimensions: cfg.Dimensions})
	if err != nil {
		return "", nil, fmt.Errorf("embedders: encoding bedrock request for model %q: %w", cfg.EmbedModel, err)
	}
	return cfg.EmbedModel, body, nil
}

// BedrockDecodeEmbedding decodes one Bedrock embedding response and checks its
// width against dimensions.
func BedrockDecodeEmbedding(payload []byte, dimensions int) ([]float32, error) {
	var out struct {
		Embedding []float32 `json:"embedding"`
	}
	if err := json.Unmarshal(payload, &out); err != nil {
		return nil, fmt.Errorf("embedders: decoding bedrock response: %w", err)
	}
	if len(out.Embedding) == 0 {
		return nil, fmt.Errorf("embedders: bedrock response carried no embedding")
	}
	if err := checkWidth("bedrock", dimensions, 0, out.Embedding); err != nil {
		return nil, err
	}
	return out.Embedding, nil
}

// ensureClient builds the Bedrock runtime client on first use, so constructing
// an Embedder never loads AWS config or talks to AWS.
func (e *bedrockEmbedder) ensureClient(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client != nil {
		return nil
	}
	var opts []func(*awsconfig.LoadOptions) error
	if e.cfg.Region != "" {
		opts = append(opts, awsconfig.WithRegion(e.cfg.Region))
	}
	if e.cfg.Profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(e.cfg.Profile))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return fmt.Errorf("embedders: provider %q loading AWS config for model %q: %w",
			e.providerID, e.cfg.EmbedModel, err)
	}
	e.client = bedrockruntime.NewFromConfig(awsCfg, func(o *bedrockruntime.Options) {
		if e.cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(e.cfg.EndpointURL)
		}
	})
	return nil
}

func (e *bedrockEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	if err := e.ensureClient(ctx); err != nil {
		return nil, err
	}
	vectors := make([][]float32, 0, len(texts))
	for _, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("embedders: provider %q embedding with model %q: %w",
				e.providerID, e.cfg.EmbedModel, err)
		}
		modelID, body, err := BedrockInvokeRequest(e.cfg, text)
		if err != nil {
			return nil, fmt.Errorf("embedders: provider %q: %w", e.providerID, err)
		}
		out, err := e.client.InvokeModel(ctx, &bedrockruntime.InvokeModelInput{
			ModelId:     aws.String(modelID),
			Body:        body,
			ContentType: aws.String("application/json"),
			Accept:      aws.String("application/json"),
		})
		if err != nil {
			return nil, fmt.Errorf("embedders: provider %q invoking bedrock model %q: %w",
				e.providerID, modelID, err)
		}
		vec, err := BedrockDecodeEmbedding(out.Body, e.cfg.Dimensions)
		if err != nil {
			return nil, fmt.Errorf("embedders: provider %q model %q: %w", e.providerID, modelID, err)
		}
		vectors = append(vectors, vec)
	}
	return vectors, nil
}
