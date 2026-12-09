//go:build integration

/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx_test

import (
	"context"
	"math"
	"testing"

	"github.com/johnewart/pyxis/embed/onnx"
)

// Runs the real model: downloads it into a temp cache, embeds, and checks the
// vectors are the width the model declares, unit length, and stable.
func TestONNXEmbedder_RealModel(t *testing.T) {
	ctx := context.Background()

	// Like the other integration suites, this one self-skips when the asset it
	// needs is unavailable: DefaultModel ships without a pinned digest, and an
	// unverifiable model file is refused rather than downloaded. A host that
	// wants this suite to run declares the digest it trusts.
	if !onnx.DefaultModel.Fetchable() {
		t.Skipf("no pinned SHA256 for model %q: set one to run the real-model suite", onnx.DefaultModel.ID)
	}

	e, err := onnx.New(ctx, onnx.Options{Model: onnx.DefaultModel, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("constructing the ONNX embedder: %v", err)
	}
	defer e.Close()

	texts := []string{"quarterly compensation review", "a photo of a cat"}
	vecs, err := e.Embed(ctx, texts)
	if err != nil {
		t.Fatalf("embedding: %v", err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("got %d vectors, want %d", len(vecs), len(texts))
	}
	for i, v := range vecs {
		if len(v) != 384 {
			t.Fatalf("vector %d has width %d, want 384", i, len(v))
		}
		var sum float64
		for _, f := range v {
			sum += float64(f) * float64(f)
		}
		if n := math.Sqrt(sum); math.Abs(n-1) > 1e-4 {
			t.Fatalf("vector %d has length %v, want 1 within 1e-4", i, n)
		}
	}

	again, err := e.Embed(ctx, []string{texts[0]})
	if err != nil {
		t.Fatalf("embedding the same text again: %v", err)
	}
	for i := range vecs[0] {
		if again[0][i] != vecs[0][i] {
			t.Fatalf("embedding %q twice differs at index %d: %v vs %v", texts[0], i, vecs[0][i], again[0][i])
		}
	}
}
