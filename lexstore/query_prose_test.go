package lexstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// A sentence-length question ranks like its content words: the stopwords in it
// add nothing and must not drag in chunks that merely contain "the" or "is".
func TestProseQueryRanksLikeItsContentWords(t *testing.T) {
	s := openT(t, Options{})
	put(t, s, "sp", "notes.go", UpsertOptions{},
		sym("notes.go", "NotesPage", "func NotesPage() { browse(notes) }"))
	put(t, s, "sp", "filler.go", UpsertOptions{},
		sym("filler.go", "isThe", "// this is the thing that it is, and it is what it is\nfunc isThe() {}"))
	for _, mode := range []QueryMode{ModeKeyword, ModeName, ModeHybrid} {
		prose := q(t, s, "sp", "I think the notes page is hard to browse, what do you think?", QueryFilter{}, QueryOptions{Mode: mode})
		if len(prose) == 0 || prose[0].LogicalDocumentID != "notes.go::NotesPage" {
			t.Errorf("%s: prose query top hit = %v, want notes.go::NotesPage first", mode, ids(prose))
		}
		for _, h := range prose {
			if h.LogicalDocumentID == "filler.go::isThe" && mode == ModeKeyword {
				t.Errorf("%s: a chunk matching only stopwords was returned: %v", mode, ids(prose))
			}
		}
	}
}

// A query of nothing but stopwords still searches: they are dropped only when
// something else is left.
func TestAllStopwordQueryStillSearches(t *testing.T) {
	s := openT(t, Options{})
	put(t, s, "sp", "a.go", UpsertOptions{}, sym("a.go", "this", "func this() {}"))
	if got := q(t, s, "sp", "this", QueryFilter{}, QueryOptions{Mode: ModeKeyword}); len(got) == 0 {
		t.Fatal("an all-stopword query returned nothing")
	}
}

// A term in nearly every chunk of a large corpus is skipped rather than read
// in full; the rare term decides the ranking.
func TestCommonTermIsSkippedInLargeCorpus(t *testing.T) {
	s := openT(t, Options{})
	n := commonTermFloor + 200
	docs := make([]DocumentIn, 0, n)
	for i := 0; i < n; i++ {
		name := fmt.Sprintf("fn%d", i)
		body := fmt.Sprintf("func %s() { widget() }", name)
		if i == 7 {
			body = "func fn7() { widget(); zanzibar() }"
		}
		docs = append(docs, sym("big.go", name, body))
	}
	put(t, s, "sp", "big.go", UpsertOptions{}, docs...)

	got := q(t, s, "sp", "widget zanzibar", QueryFilter{}, QueryOptions{Mode: ModeKeyword, Limit: 5})
	if len(got) != 1 || got[0].LogicalDocumentID != "big.go::fn7" {
		t.Fatalf("got %v, want only big.go::fn7 (widget is in every chunk and is skipped)", ids(got))
	}
	if got := q(t, s, "sp", "widget", QueryFilter{}, QueryOptions{Mode: ModeKeyword}); len(got) != 0 {
		t.Fatalf("a query of only an everywhere-term returned %d hits, want 0", len(got))
	}
}

// A canceled query stops and says so instead of running to completion.
func TestQueryHonorsCanceledContext(t *testing.T) {
	s := openT(t, Options{})
	put(t, s, "sp", "a.go", UpsertOptions{}, sym("a.go", "Alpha", "func Alpha() {}"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, mode := range []QueryMode{ModeKeyword, ModeName, ModeHybrid} {
		if _, err := s.Query(ctx, "sp", "alpha", QueryFilter{}, QueryOptions{Mode: mode}); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", mode, err)
		}
	}
}

func TestDecodePostingRejectsMalformed(t *testing.T) {
	if tf, l, src, part := decodePosting([]byte("x\x0010\x00src\x00")); tf != 0 || l != 0 || src != "" || part != "" {
		t.Fatalf("malformed posting decoded as (%d, %d, %q, %q)", tf, l, src, part)
	}
	if tf, l, src, _ := decodePosting(encodePosting(3, 12, "repo", "")); tf != 3 || l != 12 || src != "repo" {
		t.Fatalf("round trip = (%d, %d, %q)", tf, l, src)
	}
}

// BenchmarkProseQuery is a sentence-length question against a few thousand
// chunks that share common words: the shape that used to take seconds.
func BenchmarkProseQuery(b *testing.B) {
	s, err := Open(b.TempDir(), Options{})
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	words := []string{"search", "graph", "seed", "index", "query", "session", "build", "partition"}
	for f := 0; f < 40; f++ {
		path := fmt.Sprintf("pkg/file%d.go", f)
		docs := make([]DocumentIn, 0, 100)
		for i := 0; i < 100; i++ {
			w := words[(f+i)%len(words)]
			name := fmt.Sprintf("%sHandler%d_%d", w, f, i)
			docs = append(docs, sym(path, name, fmt.Sprintf("// the %s is used by this and that\nfunc %s() { return the %s for it }", w, name, w)))
		}
		if _, err := s.ReplaceFileDocuments(context.Background(), "sp", path, docs, UpsertOptions{PreChunked: true}); err != nil {
			b.Fatal(err)
		}
	}
	text := "I think our non-semantic search has made the initial graph seed much less effective than it used to be - thoughts?"
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := s.Query(context.Background(), "sp", text, QueryFilter{}, QueryOptions{Limit: 15, Rerank: true}); err != nil {
			b.Fatal(err)
		}
	}
}
