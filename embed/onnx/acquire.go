/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

// Package onnx implements embed.Embedder with a local ONNX model run in
// process by onnxruntime.
//
// A host that only wants embed.Hashing simply does not import this package.
// It used to be a module of its own so that the root module never required
// onnxruntime, but the root has never built without cgo anyway
// (internal/store uses mattn/go-sqlite3), so the separation protected a
// property this repo does not have -- while making the embedder unreachable
// to anyone outside this checkout, since a nested module has to be published
// and tagged in its own right.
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

/*
 * modelRevision is the HuggingFace commit the default model and vocabulary are
 * fetched from.
 *
 * PINNED TO A COMMIT, not to main, and this is the whole trick: resolve/main
 * serves whatever the repository holds today, so a model can change underneath
 * a deployment with nothing to notice it. It already did -- the size recorded
 * here was 90387606 while main served 90405214, a different file, and because
 * no digest was declared nothing ever checked.
 *
 * The commit fixes WHICH file; the SHA256 below proves you received it. Either
 * alone is weaker: a commit without a digest still trusts the transport, and a
 * digest without a commit means a legitimate upstream update reads as a
 * corrupt download.
 */
const modelRevision = "1110a243fdf4706b3f48f1d95db1a4f5529b4d41"

/*
 * DefaultModel is the model this package uses when a caller does not pick one:
 * all-MiniLM-L6-v2, 384 dimensions.
 *
 * The digest is declared here rather than left to each host. It used to be
 * empty, on the principle that a host should say which bytes it trusts -- but
 * every host would have declared the same value for the same published file,
 * so the empty field asked a question with one answer and refused to run until
 * somebody typed it. A host that genuinely wants other weights still overrides
 * Options.Model.
 *
 * The SHA256 is HuggingFace's own LFS object id for this path at
 * modelRevision, not a hash of bytes that happened to arrive here.
 */
var DefaultModel = embed.Model{
	ID:         "all-MiniLM-L6-v2",
	Dimensions: 384,
	URL:        "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/" + modelRevision + "/onnx/model.onnx",
	SHA256:     "6fd5d72fe4589f189f8ebc006442dbb529bb7ce38f8082112682524616046452",
	SizeBytes:  90405214,
	Note:       "Sentence-transformers all-MiniLM-L6-v2, 384-dimensional sentence embeddings.",
}

// DefaultVocab is the WordPiece vocabulary that goes with DefaultModel.
//
// vocab.txt is small enough that HuggingFace does not keep it in LFS, so this
// digest was computed from the fetched file rather than read from an LFS
// object id. Its size matches what this package has recorded since the
// vocabulary was first added, which the model's did not.
var DefaultVocab = embed.Model{
	ID:        "all-MiniLM-L6-v2-vocab",
	URL:       "https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2/resolve/" + modelRevision + "/vocab.txt",
	SHA256:    "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3",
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
