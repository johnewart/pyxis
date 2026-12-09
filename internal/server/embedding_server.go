/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/embedprovider"
	"github.com/johnewart/pyxis/embedprovider/embedders"
	embeddingv1 "github.com/johnewart/pyxis/gen/embedding/v1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// EmbeddingServer implements embedding.v1.EmbeddingService.
//
// A request naming a provider resolves that provider through Providers and
// embeds with it. A request naming none uses the host's Embedder. Neither
// available is an error: embedding with some default backend produces vectors
// that look fine and compare badly against an index built with another model.
type EmbeddingServer struct {
	embeddingv1.UnimplementedEmbeddingServiceServer

	// Providers resolves a provider id to its config. Nil means the host
	// registered no provider registry.
	Providers embedprovider.Source
	// Embedder is the host's in-process embedder, used when a request names
	// no provider. Nil means the host configured none.
	Embedder embed.Embedder
	// HTTPClient is the client the HTTP-backed provider embedders use. Nil
	// means defaultEmbedHTTPClient, which has a timeout: a backend that
	// never answers must not hold a gRPC handler open forever.
	HTTPClient *http.Client

	// mu guards cache, which holds one built embedder per scope, provider
	// and config fingerprint. Building per request threw away the AWS
	// config and connection pools a provider embedder caches, so a
	// Bedrock call reloaded credentials on every RPC. A changed config
	// hashes to a different key, so a stale entry is never used.
	mu    sync.Mutex
	cache map[string]embed.Embedder
}

// defaultEmbedHTTPClient is what provider embedders use when the host sets no
// client of its own. http.DefaultClient has no timeout at all.
var defaultEmbedHTTPClient = &http.Client{Timeout: 2 * time.Minute}

// maxCachedEmbedders bounds the per-server embedder cache. Reaching it drops
// everything rather than tracking use order: the cost is rebuilding, not
// wrong answers.
const maxCachedEmbedders = 128

// maxEmbedTexts caps the number of texts in one Embed request.
const maxEmbedTexts = 1024

var _ embeddingv1.EmbeddingServiceServer = (*EmbeddingServer)(nil)

func (s *EmbeddingServer) Embed(ctx context.Context, req *embeddingv1.EmbedRequest) (*embeddingv1.EmbedResponse, error) {
	texts := req.GetTexts()
	if len(texts) == 0 {
		return nil, status.Error(codes.InvalidArgument, "texts is required")
	}
	if len(texts) > maxEmbedTexts {
		return nil, status.Errorf(codes.InvalidArgument, "too many texts: %d, at most %d per request", len(texts), maxEmbedTexts)
	}

	emb, modelID, err := s.resolveEmbedder(ctx, req.GetProviderId(), strings.TrimSpace(req.GetModel()))
	if err != nil {
		return nil, err
	}

	vectors, err := emb.Embed(ctx, texts)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "embed: %v", err)
	}
	if len(vectors) != len(texts) {
		return nil, status.Errorf(codes.Internal, "embedder returned %d vectors for %d texts", len(vectors), len(texts))
	}

	out := make([]*embeddingv1.Embedding, 0, len(vectors))
	for _, v := range vectors {
		out = append(out, &embeddingv1.Embedding{Values: v})
	}
	dimensions := 0
	if len(vectors) > 0 {
		dimensions = len(vectors[0])
	}
	return &embeddingv1.EmbedResponse{Embeddings: out, ModelId: modelID, Dimensions: int32(dimensions)}, nil
}

// resolveEmbedder picks the embedder for one request and reports the model id
// to echo back.
// A non-empty model names the model to embed with: for a provider it replaces
// the configured embed model, and for the host's in-process embedder, which
// runs one model only, anything but that model is refused rather than quietly
// embedded with another.
func (s *EmbeddingServer) resolveEmbedder(ctx context.Context, providerID, model string) (embed.Embedder, string, error) {
	if providerID == "" {
		if s.Embedder == nil {
			return nil, "", status.Error(codes.FailedPrecondition, "no embedder: the request named no provider and this host has no embedder configured")
		}
		hostModel := hostEmbedderModelID(s.Embedder)
		if model != "" && model != hostModel {
			return nil, "", status.Errorf(codes.InvalidArgument, "model %q was requested but this host's embedder runs %q; name a provider that serves %q", model, hostModel, model)
		}
		return s.Embedder, hostModel, nil
	}

	if s.Providers == nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "provider %q cannot be resolved: this host has no embedding provider source configured", providerID)
	}
	sc, err := serverutil.ScopeFromContext(ctx)
	if err != nil {
		return nil, "", err
	}
	cfg, err := s.Providers.Get(ctx, sc, providerID)
	if err != nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "resolve embedding provider %q: %v", providerID, err)
	}
	if cfg == nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "embedding provider %q is not registered for %s", providerID, sc)
	}

	if model != "" {
		cfg = withEmbedModel(cfg, model)
	}

	emb, err := s.embedderFor(sc.String(), cfg)
	if err != nil {
		return nil, "", status.Errorf(codes.FailedPrecondition, "build embedder for provider %q: %v", providerID, err)
	}
	if emb == nil {
		return nil, "", status.Errorf(codes.Internal, "build embedder for provider %q: %v", providerID, fmt.Errorf("nil embedder"))
	}
	return emb, modelIDFor(cfg), nil
}

// embedderFor returns the embedder for one config, building it the first time
// and reusing it afterwards.
func (s *EmbeddingServer) embedderFor(scope string, cfg *embedprovider.Config) (embed.Embedder, error) {
	key := scope + "\x00" + configFingerprint(cfg)

	s.mu.Lock()
	defer s.mu.Unlock()
	if emb, ok := s.cache[key]; ok {
		return emb, nil
	}

	client := s.HTTPClient
	if client == nil {
		client = defaultEmbedHTTPClient
	}
	emb, err := embedders.New(cfg, embedders.WithHTTPClient(client))
	if err != nil {
		return nil, err
	}
	if s.cache == nil || len(s.cache) >= maxCachedEmbedders {
		s.cache = make(map[string]embed.Embedder, 8)
	}
	s.cache[key] = emb
	return emb, nil
}

// withEmbedModel returns a copy of cfg that embeds with model, leaving the
// caller's config untouched. The registered Dimensions describe the provider's
// registered model, so when the request names a different model the copy drops
// Dimensions: a second model may be a different width, and the real width is
// reported back in EmbedResponse.dimensions instead of failing the request.
func withEmbedModel(cfg *embedprovider.Config, model string) *embedprovider.Config {
	out := *cfg
	switch {
	case cfg.Ollama != nil:
		c := *cfg.Ollama
		if c.EmbedModel != model {
			c.Dimensions = 0
		}
		c.EmbedModel = model
		out.Ollama = &c
	case cfg.OpenAICompat != nil:
		c := *cfg.OpenAICompat
		if c.EmbedModel != model {
			c.Dimensions = 0
		}
		c.EmbedModel = model
		out.OpenAICompat = &c
	case cfg.Bedrock != nil:
		c := *cfg.Bedrock
		if c.EmbedModel != model {
			c.Dimensions = 0
		}
		c.EmbedModel = model
		out.Bedrock = &c
	}
	return &out
}

// configFingerprint is a string that changes whenever anything a built
// embedder depends on changes, so the cache cannot hand back an embedder for
// an older config. The API key is hashed rather than included.
func configFingerprint(cfg *embedprovider.Config) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s", cfg.ProviderID, cfg.Kind)
	if c := cfg.Ollama; c != nil {
		fmt.Fprintf(&b, "|ollama:%s,%s,%d", c.BaseURL, c.EmbedModel, c.Dimensions)
	}
	if c := cfg.OpenAICompat; c != nil {
		fmt.Fprintf(&b, "|openai:%s,%s,%d,%s", c.BaseURL, c.EmbedModel, c.Dimensions, hashSecret(c.APIKey))
	}
	if c := cfg.Bedrock; c != nil {
		fmt.Fprintf(&b, "|bedrock:%s,%s,%s,%d,%s", c.Region, c.Profile, c.EmbedModel, c.Dimensions, c.EndpointURL)
	}
	return b.String()
}

// hashSecret reports a short digest of a secret, so a changed key changes the
// cache key without the key itself being kept in it.
func hashSecret(s string) string {
	if s == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// hostEmbedderModelID reports the model id for the host's in-process embedder,
// so a response always says what it embedded with. An embedder that names
// itself is asked; the hashing stub reports its own name; anything else
// reports its Go type, which is more useful to a caller than an empty string.
func hostEmbedderModelID(e embed.Embedder) string {
	switch v := e.(type) {
	case interface{ ModelID() string }:
		if id := v.ModelID(); id != "" {
			return id
		}
	case embed.Hashing:
		return embed.HashingModel(v.Dimensions).ID
	case *embed.Hashing:
		if v != nil {
			return embed.HashingModel(v.Dimensions).ID
		}
	}
	return fmt.Sprintf("%T", e)
}

// modelIDFor reports the model a config embeds with, for the response.
func modelIDFor(cfg *embedprovider.Config) string {
	switch {
	case cfg.Ollama != nil:
		return cfg.Ollama.EmbedModel
	case cfg.OpenAICompat != nil:
		return cfg.OpenAICompat.EmbedModel
	case cfg.Bedrock != nil:
		return cfg.Bedrock.EmbedModel
	default:
		return ""
	}
}
