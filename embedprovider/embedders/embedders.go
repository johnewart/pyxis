/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

// Package embedders turns a resolved embedprovider.Config into an
// embed.Embedder.
//
// Each backend family in embedprovider gets one implementation here. The HTTP
// ones (Ollama and OpenAI-compatible) use net/http and encoding/json only: one
// batched request per Embed call, the caller's context on the request so
// cancellation propagates, and one vector per input text in input order.
//
// Every implementation checks the width of the vectors it got back against the
// configured Dimensions and fails loudly on a mismatch, because an index built
// at one width compared against another produces answers that look fine and
// are wrong.
package embedders

import (
	"fmt"
	"net/http"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/embedprovider"
)

// options collects the settings New accepts.
type options struct {
	httpClient *http.Client
}

// Option changes how New builds an Embedder.
type Option func(*options)

// WithHTTPClient makes the HTTP-backed embedders (Ollama and
// OpenAI-compatible) use client instead of http.DefaultClient. Tests point it
// at an httptest server's client; callers can use it for timeouts or proxies.
func WithHTTPClient(client *http.Client) Option {
	return func(o *options) {
		if client != nil {
			o.httpClient = client
		}
	}
}

// New returns the Embedder for cfg's Kind. An unknown Kind, a nil cfg or a
// config whose matching pointer field is unset returns a nil Embedder and an
// error: there is no safe default backend to fall back to.
func New(cfg *embedprovider.Config, opts ...Option) (embed.Embedder, error) {
	if cfg == nil {
		return nil, fmt.Errorf("embedders: nil config")
	}
	o := options{httpClient: http.DefaultClient}
	for _, opt := range opts {
		opt(&o)
	}
	switch cfg.Kind {
	case embedprovider.KindOllama:
		if cfg.Ollama == nil {
			return nil, fmt.Errorf("embedders: provider %q has kind %q but no Ollama config", cfg.ProviderID, cfg.Kind)
		}
		return newOllama(cfg.ProviderID, cfg.Ollama, o.httpClient), nil
	case embedprovider.KindOpenAICompat:
		if cfg.OpenAICompat == nil {
			return nil, fmt.Errorf("embedders: provider %q has kind %q but no OpenAICompat config", cfg.ProviderID, cfg.Kind)
		}
		return newOpenAICompat(cfg.ProviderID, cfg.OpenAICompat, o.httpClient), nil
	case embedprovider.KindBedrock:
		if cfg.Bedrock == nil {
			return nil, fmt.Errorf("embedders: provider %q has kind %q but no Bedrock config", cfg.ProviderID, cfg.Kind)
		}
		return newBedrock(cfg.ProviderID, cfg.Bedrock), nil
	default:
		return nil, fmt.Errorf("embedders: provider %q has unknown kind %q", cfg.ProviderID, cfg.Kind)
	}
}

// checkWidth reports a mismatch between the configured Dimensions and the
// width of a returned vector. A Dimensions of 0 means the config did not say,
// so there is nothing to check.
func checkWidth(providerID string, dimensions int, index int, vec []float32) error {
	if dimensions <= 0 || len(vec) == dimensions {
		return nil
	}
	return fmt.Errorf("embedders: provider %q returned vector %d with dimension %d, want dimension %d",
		providerID, index, len(vec), dimensions)
}
