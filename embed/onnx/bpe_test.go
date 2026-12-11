package onnx

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

/*
 * A byte-level BPE tokenizer built here, over a vocabulary built here.
 *
 * Synthetic rather than a real model's 50k-token file: the properties worth
 * asserting -- that every byte survives, that merges apply in rank order --
 * are properties of the algorithm, and a fixture small enough to reason about
 * is the only way a failure says WHICH property broke rather than just "the
 * ids changed".
 *
 * The vocabulary covers all 256 byte symbols (as every byte-level vocabulary
 * does) plus a handful of merged pieces.
 */
func testBPE(t *testing.T, merges []string, extra ...string) *bpeTokenizer {
	t.Helper()
	vocab := map[string]int64{}
	var next int64
	for b := 0; b < 256; b++ {
		vocab[string(byteToRune[byte(b)])] = next
		next++
	}
	for _, piece := range extra {
		if _, seen := vocab[piece]; !seen {
			vocab[piece] = next
			next++
		}
	}
	doc := map[string]any{
		"added_tokens": []map[string]any{
			{"id": next, "content": "[CLS]", "special": true},
			{"id": next + 1, "content": "[SEP]", "special": true},
			{"id": next + 2, "content": "[PAD]", "special": true},
		},
		"model": map[string]any{"type": "BPE", "vocab": vocab, "merges": merges},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("building the fixture: %v", err)
	}
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	tok, err := loadBPE(path)
	if err != nil {
		t.Fatalf("loading the fixture: %v", err)
	}
	return tok
}

/*
 * Every byte comes back.
 *
 * This is THE correctness check available without a reference implementation
 * to compare ids against. Byte-level BPE is lossless by construction, so if
 * a text does not survive encode-then-decode, the tokenizer is wrong --
 * whatever the ids happened to be. Accented text, emoji and runs of
 * whitespace are here because they are where a byte-level scheme is got
 * wrong: each is multi-byte or shares a pre-tokenizer rule with something
 * else.
 */
func TestBPERoundTripsEveryText(t *testing.T) {
	tok := testBPE(t, []string{"Ġ t", "Ġt he", "l l"}, "Ġt", "Ġthe", "ll")
	for _, text := range []string{
		"the quick brown fox",
		"Hello, World! 123",
		"café naïve résumé",
		"emoji \U0001F600 and \U0001F3E6",
		"  leading and  internal   spaces  ",
		"tabs\tand\nnewlines",
		"don't can't we'll they've I'm",
		"",
	} {
		got := tok.decode(tok.encode(text).inputIDs)
		if got != text {
			t.Errorf("round trip changed the text:\n  in  %q\n  out %q", text, got)
		}
	}
}

/*
 * Merges apply by RANK, not by position or length.
 *
 * The rank order is the tokenizer. With "l l" ranked ahead of "he l", "hell"
 * must be built by merging the two l's first; applying merges left to right
 * instead would produce different tokens and nothing would report it.
 */
func TestBPEMergesInRankOrder(t *testing.T) {
	tok := testBPE(t, []string{"l l", "he ll"}, "ll", "he", "hell")
	got := tok.bpe("hell")
	want := []string{"h", "e", "ll"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("bpe(hell) = %v, want %v (the ll merge outranks he+ll)", got, want)
	}

	/*
	 * Ranking the same merges differently must change the answer.
	 *
	 * Here "h e" and "he l" outrank "l l", so the word is built left to
	 * right into "hel" + "l" instead. Same text, same available merges,
	 * different order, different tokens -- which is the whole point, and
	 * if both orders agreed it would mean ranks were never consulted.
	 */
	flipped := testBPE(t, []string{"h e", "he l", "l l"}, "he", "hel", "ll")
	if got, want := strings.Join(flipped.bpe("hell"), "|"), "hel|l"; got != want {
		t.Errorf("flipped bpe(hell) = %v, want %v", got, want)
	}
	if a, b := strings.Join(tok.bpe("hell"), "|"), strings.Join(flipped.bpe("hell"), "|"); a == b {
		t.Errorf("both rank orders produced %q; merge ranks are being ignored", a)
	}
}

/*
 * A leading space belongs to the word that follows it.
 *
 * "Ġthe" and "the" are different tokens in these vocabularies, and which one
 * a word gets is decided entirely by the pre-tokenizer. Getting this wrong is
 * invisible -- every text still tokenizes -- and halves the model's accuracy.
 */
func TestBPEPreTokenizerKeepsLeadingSpaceWithTheWord(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"the cat", []string{"the", " cat"}},
		{"a  b", []string{"a", " ", " b"}},
		{"end ", []string{"end", " "}},
		{"1 2", []string{"1", " 2"}},
		{"hi!there", []string{"hi", "!", "there"}},
	} {
		got := preTokenize(c.text)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("preTokenize(%q) = %q, want %q", c.text, got, c.want)
		}
	}
}

// Special tokens are found by content, because their ids differ per model.
func TestBPEBracketsWithTheModelsOwnSpecialTokens(t *testing.T) {
	tok := testBPE(t, []string{"Ġ t"}, "Ġt")
	ids := tok.encode("test").inputIDs
	if len(ids) < 2 {
		t.Fatalf("encoded to %d ids", len(ids))
	}
	if ids[0] != tok.cls || ids[len(ids)-1] != tok.sep {
		t.Errorf("sequence is %v; want it bracketed by [CLS]=%d and [SEP]=%d", ids, tok.cls, tok.sep)
	}
}

// A file that is not BPE is refused, rather than read as one and silently
// producing byte-per-token nonsense.
func TestBPERefusesANonBPETokenizer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokenizer.json")
	body := `{"model":{"type":"Unigram","vocab":{"a":0},"merges":["a b"]}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the fixture: %v", err)
	}
	if _, err := loadBPE(path); err == nil {
		t.Fatal("a Unigram tokenizer was accepted as BPE")
	} else if !strings.Contains(err.Error(), "Unigram") {
		t.Errorf("error does not name the model type it found: %v", err)
	}
}

// Both merge-list shapes are read: older files write "a b", newer ones
// ["a","b"], and reading only one silently yields a tokenizer with no merges.
func TestBPEReadsBothMergeListShapes(t *testing.T) {
	flat, err := parseMerges(json.RawMessage(`["Ġ t","Ġt he"]`))
	if err != nil {
		t.Fatalf("flat merges: %v", err)
	}
	pairs, err := parseMerges(json.RawMessage(`[["Ġ","t"],["Ġt","he"]]`))
	if err != nil {
		t.Fatalf("paired merges: %v", err)
	}
	if strings.Join(flat, "|") != strings.Join(pairs, "|") {
		t.Errorf("the two shapes parsed differently: %q against %q", flat, pairs)
	}
}
