//go:build integration

/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx_test

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/johnewart/pyxis/embed/onnx"
)

// Runs the real model: downloads it into a temp cache, embeds, and checks the
// vectors are the width the model declares, unit length, and stable.
func TestONNXEmbedder_RealModel(t *testing.T) {
	ctx := context.Background()

	// DefaultModel now pins a revision and a digest, so this suite RUNS: it
	// downloads ~90MB on a cold cache and verifies it before loading.
	//
	// The guard stays for the case it was always really about: a build whose
	// model declares no digest cannot be verified, and an unverifiable model
	// file is refused rather than downloaded. That is a skip, not a failure,
	// because it means the asset is unavailable rather than wrong.
	if !onnx.DefaultModel.Fetchable() {
		t.Skipf("model %q declares no SHA256, so it cannot be verified or fetched", onnx.DefaultModel.ID)
	}

	e, err := onnx.New(ctx, onnx.Options{Model: onnx.DefaultModel, CacheDir: t.TempDir()})
	if errors.Is(err, onnx.ErrRuntimeUnavailable) {
		// The machine has no onnxruntime, exactly as it might have no claude
		// or gemini CLI. An absent asset is a skip; a broken embedder is a
		// failure, and conflating them makes this suite red everywhere the
		// library is not installed -- which is most places, by default.
		t.Skipf("onnxruntime is not available on this machine: %v", err)
	}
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
