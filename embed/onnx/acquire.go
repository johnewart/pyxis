/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

// Package onnx implements embed.Embedder with a local ONNX model run in
// process by onnxruntime.
//
// It is a module of its own, nested under the pyxis import path, so that the
// root module never requires onnxruntime: Go excludes a nested-module
// directory from its parent, so a host that only wants embed.Hashing never
// pulls the runtime in.
package onnx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/johnewart/pyxis/embed"
)

// DefaultModel is the model this package uses when a caller does not pick one:
// all-MiniLM-L6-v2, 384 dimensions.
var DefaultModel = embed.Model{
	ID:         "all-MiniLM-L6-v2",
	Dimensions: 384,
	URL:        "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/main/onnx/model.onnx",
	SHA256:     "", // Not pinned here: a host that wants to fetch it declares the digest it trusts.
	SizeBytes:  90387606,
	Note:       "Sentence-transformers all-MiniLM-L6-v2, 384-dimensional sentence embeddings.",
}

// DefaultVocab is the WordPiece vocabulary that goes with DefaultModel.
var DefaultVocab = embed.Model{
	ID:        "all-MiniLM-L6-v2-vocab",
	URL:       "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/main/vocab.txt",
	SHA256:    "",
	Note:      "WordPiece vocabulary for all-MiniLM-L6-v2.",
	SizeBytes: 231508,
}

// EnsureModel returns the path of m's file inside cacheDir, downloading it
// first if it is not there yet.
//
// A model file is executable input to a runtime, so a model that cannot be
// verified (no URL, or a URL with no declared SHA256) is refused before
// anything is fetched, and a download whose digest does not match what the
// model declares is deleted and refused rather than loaded.
func EnsureModel(ctx context.Context, m embed.Model, cacheDir string) (string, error) {
	if cacheDir == "" {
		return "", fmt.Errorf("onnx: no cache directory given for model %q (set LLMD_EMBEDDING_CACHE_DIR)", m.ID)
	}
	if !m.Fetchable() {
		return "", fmt.Errorf("onnx: model %q cannot be verified: it declares URL %q and SHA256 %q, and a model file with no digest is refused rather than loaded", m.ID, m.URL, m.SHA256)
	}

	dest := filepath.Join(cacheDir, cacheName(m))
	if _, err := os.Stat(dest); err == nil {
		return dest, nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("onnx: checking cached model %s: %w", dest, err)
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("onnx: creating cache directory %s: %w", cacheDir, err)
	}

	tmp, err := os.CreateTemp(cacheDir, "."+m.ID+".download-*")
	if err != nil {
		return "", fmt.Errorf("onnx: creating a temporary file for model %q in %s: %w", m.ID, cacheDir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		// Harmless once the file has been renamed into place.
		_ = os.Remove(tmpName)
	}()

	sum, err := downloadTo(ctx, tmp, m.URL)
	if cerr := tmp.Close(); cerr != nil && err == nil {
		err = fmt.Errorf("closing %s: %w", tmpName, cerr)
	}
	if err != nil {
		return "", fmt.Errorf("onnx: downloading model %q from %s: %w", m.ID, m.URL, err)
	}

	if !strings.EqualFold(sum, m.SHA256) {
		if rerr := os.Remove(tmpName); rerr != nil && !os.IsNotExist(rerr) {
			return "", fmt.Errorf("onnx: model %q has digest %s, want %s; also failed to remove the partial download %s: %w", m.ID, sum, m.SHA256, tmpName, rerr)
		}
		return "", fmt.Errorf("onnx: refusing model %q: downloaded bytes hash to %s but the model declares %s", m.ID, sum, m.SHA256)
	}

	if err := os.Rename(tmpName, dest); err != nil {
		return "", fmt.Errorf("onnx: moving the verified model %q into %s: %w", m.ID, dest, err)
	}
	return dest, nil
}

// downloadTo copies the body at url into w, returning its lower-case hex
// SHA256.
func downloadTo(ctx context.Context, w io.Writer, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("building the request: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching: HTTP %s", resp.Status)
	}

	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", fmt.Errorf("reading the body: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// cacheName is the file name a verified model is cached under: the model's ID,
// its digest (so a changed digest is a different file) and the URL's
// extension.
func cacheName(m embed.Model) string {
	ext := path.Ext(path.Base(m.URL))
	digest := m.SHA256
	if len(digest) > 12 {
		digest = digest[:12]
	}
	return fmt.Sprintf("%s-%s%s", strings.ReplaceAll(m.ID, "/", "_"), digest, ext)
}
