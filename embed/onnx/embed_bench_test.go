//go:build integration

/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/johnewart/pyxis/embed/onnx"
)

/*
 * How long one embedding actually takes, with the model already loaded.
 *
 * This exists because "is a pure-Go ONNX runtime too slow?" is not answerable
 * from first principles, and the interesting question is not the RATIO between
 * runtimes but whether either fits a budget. A caller that embeds one short
 * prompt inline, on a request somebody is waiting for, can afford tens of
 * milliseconds and cannot afford hundreds; the taxonomy or corpus it compares
 * against is embedded once at startup, where even a slow runtime is free.
 *
 * So: measure one short text, and a small batch, with the session warm. The
 * download and model load are deliberately outside the timed loop -- they
 * happen once per process, not per call.
 *
 * Run with a cached model to avoid timing the network:
 *
 *	ONNXRUNTIME_LIB_PATH=/opt/homebrew/lib/libonnxruntime.dylib \
 *	LLMD_EMBEDDING_CACHE_DIR=$HOME/.cache/llmd-embeddings \
 *	go test -tags=integration -run x -bench ONNX -benchtime=20x ./embed/onnx/...
 */
func BenchmarkONNXEmbed(b *testing.B) {
	ctx := context.Background()

	// A persistent cache keeps the 90MB download out of the measurement on
	// every run but the first.
	cacheDir := os.Getenv("LLMD_EMBEDDING_CACHE_DIR")
	if cacheDir == "" {
		cacheDir = filepath.Join(b.TempDir(), "models")
	}

	e, err := onnx.New(ctx, onnx.Options{Model: onnx.DefaultModel, CacheDir: cacheDir})
	if errors.Is(err, onnx.ErrRuntimeUnavailable) {
		b.Skipf("onnxruntime is not available on this machine: %v", err)
	}
	if err != nil {
		b.Fatalf("constructing the ONNX embedder: %v", err)
	}
	defer e.Close()

	// Representative of what a purpose or classification rung sends: one
	// short sentence, not a document.
	one := []string{"show me the payroll for all our employees"}

	// What a taxonomy load looks like: a handful of short descriptions in
	// one call. Batched, because that is how a startup pass would do it.
	many := []string{
		"Producing invoices, billable-hours reports and month-end close figures.",
		"Aggregate revenue trends, forecasting and pipeline analysis.",
		"Pursuing overdue customer accounts.",
		"Salary banding, pay equity analysis and compensation cycles.",
		"Answering customer support tickets.",
		"Diagnosing a reported problem from recent orders.",
		"Paying employees, tax withholding and benefits administration.",
		"Detecting fraudulent transactions and account takeover.",
	}

	// Warm: the first call through a fresh session is not what a caller
	// experiences on the hundredth, and it is the hundredth that decides
	// whether this fits inline.
	if _, err := e.Embed(ctx, one); err != nil {
		b.Fatalf("warming up: %v", err)
	}

	b.Run("one short text", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := e.Embed(ctx, one); err != nil {
				b.Fatalf("embedding: %v", err)
			}
		}
	})

	b.Run("eight descriptions batched", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := e.Embed(ctx, many); err != nil {
				b.Fatalf("embedding: %v", err)
			}
		}
	})
}
