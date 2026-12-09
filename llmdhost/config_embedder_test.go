/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package llmdhost_test

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/llmdhost"
)

// Config.Embedder is the opt-in seam: a host may set any embed.Embedder, or
// leave it nil and get none.
func TestConfigEmbedderAcceptsHashingOrNil(t *testing.T) {
	cfg := llmdhost.Config{Embedder: embed.Hashing{}}

	var e embed.Embedder = cfg.Embedder
	if e == nil {
		t.Fatal("Config.Embedder is nil after being set to embed.Hashing{}")
	}

	vecs, err := e.Embed(context.Background(), []string{"quarterly compensation review"})
	if err != nil {
		t.Fatalf("embedding through Config.Embedder: %v", err)
	}
	if len(vecs) != 1 {
		t.Fatalf("got %d vectors, want 1", len(vecs))
	}
	if len(vecs[0]) != embed.DefaultHashingDimensions {
		t.Fatalf("vector width %d, want %d", len(vecs[0]), embed.DefaultHashingDimensions)
	}

	if zero := (llmdhost.Config{}); zero.Embedder != nil {
		t.Fatalf("zero Config has Embedder %#v, want nil", zero.Embedder)
	}
}
