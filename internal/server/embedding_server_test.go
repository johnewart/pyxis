/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 * SPDX-License-Identifier: Apache-2.0
 */

package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/johnewart/pyxis/embed"
	"github.com/johnewart/pyxis/embedprovider"
	embeddingv1 "github.com/johnewart/pyxis/gen/embedding/v1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/tenantscope"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// stubSource is a test embedprovider.Source: it records the provider id it was
// asked for and answers with one fixed config.
type stubSource struct {
	askedFor []string
	cfg      *embedprovider.Config
	err      error
}

func (s *stubSource) Get(ctx context.Context, sc tenantscope.Scope, providerID string) (*embedprovider.Config, error) {
	s.askedFor = append(s.askedFor, providerID)
	if s.err != nil {
		return nil, s.err
	}
	return s.cfg, nil
}

// fakeOllama serves the /api/embed endpoint the Ollama embedder calls, so the
// provider path runs through the real constructor and a real HTTP request.
func fakeOllama(t *testing.T, width int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		var in struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vectors := make([][]float32, 0, len(in.Input))
		for range in.Input {
			vectors = append(vectors, make([]float32, width))
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(map[string]any{"embeddings": vectors}); err != nil {
			t.Errorf("encode response: %v", err)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// serveEmbedding runs srv on a real TCP listener and returns a client for it.
// A gRPC connection is the thing under test: the service must be registered and
// reachable by name, not merely callable in-process.
func serveEmbedding(t *testing.T, s *EmbeddingServer) embeddingv1.EmbeddingServiceClient {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	embeddingv1.RegisterEmbeddingServiceServer(srv, s)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return embeddingv1.NewEmbeddingServiceClient(conn)
}

// embedContext carries the tenant scope every server in this package requires.
func embedContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return serverutil.Scope{TenantID: "tenant-1"}.OutgoingContext(ctx)
}

// A request naming a provider must resolve THAT provider through the host's
// Source. Embedding with some other backend produces vectors that look fine and
// compare badly against an index built with the right one.
func TestEmbedUsesRegisteredProvider(t *testing.T) {
	backend := fakeOllama(t, 8)
	src := &stubSource{cfg: &embedprovider.Config{
		ProviderID: "test-provider",
		Kind:       embedprovider.KindOllama,
		Ollama:     &embedprovider.Ollama{BaseURL: backend.URL, EmbedModel: "test-model", Dimensions: 8},
	}}
	s := &EmbeddingServer{
		Providers: src,
		// The host embedder must NOT be used when a provider is named.
		Embedder: embed.Hashing{},
	}
	client := serveEmbedding(t, s)

	providerID := "test-provider"
	resp, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{
		ProviderId: &providerID,
		Texts:      []string{"hello"},
	})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(src.askedFor) != 1 || src.askedFor[0] != "test-provider" {
		t.Fatalf("source asked for %v, want [test-provider]", src.askedFor)
	}
	if got := len(resp.GetEmbeddings()); got != 1 {
		t.Fatalf("vectors = %d, want 1", got)
	}
	if got := len(resp.GetEmbeddings()[0].GetValues()); got != 8 {
		t.Fatalf("vector width = %d, want 8 (the provider's), not the host embedder's", got)
	}
}

// With no provider named, the host's configured Embedder is the answer.
func TestEmbedFallsBackToHostEmbedder(t *testing.T) {
	client := serveEmbedding(t, &EmbeddingServer{Embedder: embed.Hashing{}})

	texts := []string{"annual salary", "date of birth"}
	resp, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{Texts: texts})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if got := len(resp.GetEmbeddings()); got != len(texts) {
		t.Fatalf("vectors = %d, want %d", got, len(texts))
	}
	for i, v := range resp.GetEmbeddings() {
		if got := len(v.GetValues()); got != embed.DefaultHashingDimensions {
			t.Fatalf("vector %d width = %d, want %d", i, got, embed.DefaultHashingDimensions)
		}
	}
	// The response says what it embedded with, even on the fallback path.
	if got, want := resp.GetModelId(), embed.HashingName; got != want {
		t.Fatalf("model_id = %q, want %q", got, want)
	}
	if got := resp.GetDimensions(); got != int32(embed.DefaultHashingDimensions) {
		t.Fatalf("dimensions = %d, want %d", got, embed.DefaultHashingDimensions)
	}
}

// One vector per text, in the order the texts were given: a caller pairs them
// up positionally, so a reordering is silently wrong data.
func TestEmbedPreservesOrder(t *testing.T) {
	client := serveEmbedding(t, &EmbeddingServer{Embedder: embed.Hashing{}})

	texts := []string{"alpha", "bravo", "charlie", "delta"}
	resp, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{Texts: texts})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	want, err := embed.Hashing{}.Embed(context.Background(), texts)
	if err != nil {
		t.Fatalf("reference Embed: %v", err)
	}
	got := resp.GetEmbeddings()
	if len(got) != len(want) {
		t.Fatalf("vectors = %d, want %d", len(got), len(want))
	}
	for i := range want {
		values := got[i].GetValues()
		if len(values) != len(want[i]) {
			t.Fatalf("vector %d width = %d, want %d", i, len(values), len(want[i]))
		}
		for j := range want[i] {
			if values[j] != want[i][j] {
				t.Fatalf("vector %d element %d = %v, want %v (order not preserved)", i, j, values[j], want[i][j])
			}
		}
	}
}

// Neither a provider nor a host embedder is a configuration error, said out
// loud. Quietly embedding with some default backend builds an index that looks
// fine and answers badly.
func TestEmbedWithoutProviderOrEmbedderErrors(t *testing.T) {
	client := serveEmbedding(t, &EmbeddingServer{})

	_, err := client.Embed(embedContext(t), &embeddingv1.EmbedRequest{Texts: []string{"hello"}})
	if got := status.Code(err); got != codes.FailedPrecondition {
		t.Fatalf("code = %v, want %v (err=%v)", got, codes.FailedPrecondition, err)
	}
	if msg := status.Convert(err).Message(); !strings.Contains(msg, "no embedder") {
		t.Fatalf("message = %q, want it to contain %q", msg, "no embedder")
	}
}
