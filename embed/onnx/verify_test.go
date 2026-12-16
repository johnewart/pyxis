/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/embed/onnx"
)

// A model file is executable input to a runtime, so one with no declared
// digest is refused before anything is fetched.
func TestEnsureModel_RefusesModelWithoutDigest(t *testing.T) {
	fetched := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = true
		if _, err := w.Write([]byte("model bytes")); err != nil {
			t.Errorf("serving model bytes: %v", err)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	m := embed.Model{ID: "no-digest", Dimensions: 384, URL: srv.URL + "/model.onnx"}

	path, err := onnx.EnsureModel(context.Background(), m, cacheDir)
	if err == nil {
		t.Fatalf("EnsureModel accepted a model with no digest, returning %q", path)
	}
	if fetched {
		t.Fatal("EnsureModel fetched the model before refusing it")
	}
	if !strings.Contains(err.Error(), m.ID) {
		t.Fatalf("error %q does not name the model %q", err, m.ID)
	}
	assertCacheEmpty(t, cacheDir)
}

// A download whose digest does not match what the model declares is refused
// rather than loaded, and nothing is left behind in the cache.
func TestEnsureModel_RefusesCorruptedDownload(t *testing.T) {
	body := []byte("these are not the bytes you declared")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := w.Write(body); err != nil {
			t.Errorf("serving model bytes: %v", err)
		}
	}))
	defer srv.Close()

	sum := sha256.Sum256(body)
	actual := hex.EncodeToString(sum[:])
	declared := strings.Repeat("ab", 32)

	cacheDir := t.TempDir()
	m := embed.Model{
		ID:         "corrupted",
		Dimensions: 384,
		URL:        srv.URL + "/model.onnx",
		SHA256:     declared,
	}

	path, err := onnx.EnsureModel(context.Background(), m, cacheDir)
	if err == nil {
		t.Fatalf("EnsureModel accepted a corrupted download, returning %q", path)
	}
	msg := err.Error()
	if !strings.Contains(msg, declared) || !strings.Contains(msg, actual) {
		t.Fatalf("error %q does not name both the declared digest %s and the actual digest %s", msg, declared, actual)
	}
	assertCacheEmpty(t, cacheDir)
}

func assertCacheEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading cache dir %s: %v", dir, err)
	}
	for _, e := range entries {
		t.Errorf("cache dir %s still holds %s after a refused download", dir, e.Name())
	}
}
