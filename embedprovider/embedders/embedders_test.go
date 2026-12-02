/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package embedders_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/johnewart/pyxis/embedprovider"
	"github.com/johnewart/pyxis/embedprovider/embedders"
)

type embedRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// pipeAddr is the address a pipeListener reports.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "embedders.test" }

// pipeListener hands the HTTP server one end of an in-process net.Pipe for
// every connection the test client dials. The sandbox these tests run in does
// not permit binding a TCP port or a Unix socket, so the httptest server is
// given this listener instead; everything above the connection is ordinary
// HTTP, with real requests and responses on the wire.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

// dial gives the server one end of a new pipe and returns the other.
func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	server, client := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.done:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// serveWith starts an httptest server handling requests with h and returns
// its base URL and a client that reaches it.
func serveWith(t *testing.T, h http.HandlerFunc) (string, *http.Client) {
	t.Helper()
	ln := newPipeListener()
	srv := &httptest.Server{
		Listener: ln,
		Config:   &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second},
	}
	srv.Start()
	t.Cleanup(func() {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Errorf("closing listener: %v", err)
		}
		srv.Config.Close()
	})

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return ln.dial(ctx)
		},
		DisableKeepAlives: true,
	}}
	return "http://embedders.test", client
}

func decodeRequest(t *testing.T, r *http.Request) embedRequest {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatalf("reading request body: %v", err)
	}
	var req embedRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decoding request body %q: %v", string(body), err)
	}
	return req
}

func TestNewOllamaEmbedsBatch(t *testing.T) {
	var gotPath, gotMethod string
	var gotReq embedRequest
	baseURL, client := serveWith(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		gotReq = decodeRequest(t, r)
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"embeddings":[[1,0,0,0],[0,1,0,0]]}`); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	cfg := &embedprovider.Config{
		ProviderID: "p1",
		Kind:       embedprovider.KindOllama,
		Ollama: &embedprovider.Ollama{
			BaseURL:    baseURL,
			EmbedModel: "nomic-embed-text",
			Dimensions: 4,
		},
	}
	e, err := embedders.New(cfg, embedders.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New(ollama config): %v", err)
	}
	vecs, err := e.Embed(context.Background(), []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("Embed(alpha, beta): %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/api/embed" {
		t.Fatalf("request was %s %s, want POST /api/embed", gotMethod, gotPath)
	}
	if gotReq.Model != "nomic-embed-text" {
		t.Fatalf("request model = %q, want nomic-embed-text", gotReq.Model)
	}
	if len(gotReq.Input) != 2 || gotReq.Input[0] != "alpha" || gotReq.Input[1] != "beta" {
		t.Fatalf("request input = %v, want [alpha beta]", gotReq.Input)
	}
	if len(vecs) != 2 {
		t.Fatalf("got %d vectors, want 2", len(vecs))
	}
	if vecs[0][0] != 1 || vecs[1][1] != 1 {
		t.Fatalf("vectors out of input order: %v", vecs)
	}
}

func TestNewOpenAICompatEmbedsBatch(t *testing.T) {
	var gotPath, gotMethod, gotAuth string
	var gotReq embedRequest
	baseURL, client := serveWith(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotMethod = r.URL.Path, r.Method
		gotAuth = r.Header.Get("Authorization")
		gotReq = decodeRequest(t, r)
		w.Header().Set("Content-Type", "application/json")
		// Deliberately out of order: the client must sort by index.
		if _, err := io.WriteString(w, `{"data":[{"index":1,"embedding":[0,1,0,0]},{"index":0,"embedding":[1,0,0,0]}]}`); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	cfg := &embedprovider.Config{
		ProviderID: "p2",
		Kind:       embedprovider.KindOpenAICompat,
		OpenAICompat: &embedprovider.OpenAICompat{
			BaseURL:    baseURL,
			APIKey:     "sk-test",
			EmbedModel: "text-embedding-3-small",
			Dimensions: 4,
		},
	}
	e, err := embedders.New(cfg, embedders.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New(openai_compat config): %v", err)
	}
	vecs, err := e.Embed(context.Background(), []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("Embed(alpha, beta): %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/embeddings" {
		t.Fatalf("request was %s %s, want POST /v1/embeddings", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q, want \"Bearer sk-test\"", gotAuth)
	}
	if gotReq.Model != "text-embedding-3-small" {
		t.Fatalf("request model = %q, want text-embedding-3-small", gotReq.Model)
	}
	if len(gotReq.Input) != 2 || gotReq.Input[0] != "alpha" || gotReq.Input[1] != "beta" {
		t.Fatalf("request input = %v, want [alpha beta]", gotReq.Input)
	}
	if len(vecs) != 2 {
		t.Fatalf("got %d vectors, want 2", len(vecs))
	}
	if vecs[0][0] != 1 || vecs[1][1] != 1 {
		t.Fatalf("vectors not ordered by response index: %v", vecs)
	}
}

func TestNewDimensionMismatchIsError(t *testing.T) {
	baseURL, client := serveWith(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if _, err := io.WriteString(w, `{"embeddings":[[1,0,0]]}`); err != nil {
			t.Errorf("writing response: %v", err)
		}
	})

	cfg := &embedprovider.Config{
		ProviderID: "p3",
		Kind:       embedprovider.KindOllama,
		Ollama: &embedprovider.Ollama{
			BaseURL:    baseURL,
			EmbedModel: "nomic-embed-text",
			Dimensions: 4,
		},
	}
	e, err := embedders.New(cfg, embedders.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New(ollama config): %v", err)
	}
	vecs, err := e.Embed(context.Background(), []string{"alpha"})
	if err == nil {
		t.Fatalf("Embed returned vectors %v and no error, want a dimension mismatch error", vecs)
	}
	msg := err.Error()
	if !strings.Contains(msg, "dimension") {
		t.Fatalf("error %q does not mention dimensions", msg)
	}
	if !strings.Contains(msg, "4") || !strings.Contains(msg, "3") {
		t.Fatalf("error %q does not name expected width 4 and actual width 3", msg)
	}
}

func TestNewUnknownKindReturnsError(t *testing.T) {
	cases := []struct {
		name string
		cfg  *embedprovider.Config
	}{
		{name: "unknown kind", cfg: &embedprovider.Config{ProviderID: "p4", Kind: "nope"}},
		{name: "empty kind", cfg: &embedprovider.Config{ProviderID: "p5"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, err := embedders.New(tc.cfg)
			if err == nil {
				t.Fatalf("New(Kind=%q) returned no error", tc.cfg.Kind)
			}
			if e != nil {
				t.Fatalf("New(Kind=%q) returned a non-nil Embedder alongside its error", tc.cfg.Kind)
			}
		})
	}
}

func TestEmbedRespectsContextCancellation(t *testing.T) {
	baseURL, client := serveWith(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	cfg := &embedprovider.Config{
		ProviderID: "p6",
		Kind:       embedprovider.KindOllama,
		Ollama: &embedprovider.Ollama{
			BaseURL:    baseURL,
			EmbedModel: "nomic-embed-text",
			Dimensions: 4,
		},
	}
	e, err := embedders.New(cfg, embedders.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New(ollama config): %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Embed(ctx, []string{"alpha"}); err == nil {
		t.Fatalf("Embed with a canceled context returned no error")
	}
}
