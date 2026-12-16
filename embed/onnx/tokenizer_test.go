/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// writeVocab writes a small WordPiece vocabulary file and returns its path.
// The line number is the token id, so the order here is the order the
// tokenizer reports.
func writeVocab(t *testing.T, tokens []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vocab.txt")
	if err := os.WriteFile(path, []byte(strings.Join(tokens, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write vocab: %v", err)
	}
	return path
}

// fixtureTokens is the vocabulary the tokenizer tests use: the special tokens
// first, then whole words and word pieces.
var fixtureTokens = []string{
	"[PAD]", "[UNK]", "[CLS]", "[SEP]",
	"cafe", "hello", "world", "!", ",",
	"play", "##ing", "##s", "中", "文",
}

func newFixtureTokenizer(t *testing.T) *tokenizer {
	t.Helper()
	tok, err := newTokenizer(writeVocab(t, fixtureTokens))
	if err != nil {
		t.Fatalf("newTokenizer: %v", err)
	}
	return tok
}

// BERT's uncased pipeline drops accents, so "café" must tokenize as "cafe".
// Keeping the accent would make the word unknown and embed text differently
// from what the model was trained on, with no error.
func TestBasicTokenizeStripsAccents(t *testing.T) {
	got := basicTokenize("Café")
	want := []string{"cafe"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("basicTokenize = %v, want %v", got, want)
	}
}

// Punctuation is split off as its own token, and whitespace separates words.
func TestBasicTokenizeSplitsPunctuation(t *testing.T) {
	got := basicTokenize("Hello, world!")
	want := []string{"hello", ",", "world", "!"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("basicTokenize = %v, want %v", got, want)
	}
}

// Each CJK character is a token of its own, the way BERT's basic tokenizer
// treats them.
func TestBasicTokenizeSplitsCJK(t *testing.T) {
	got := basicTokenize("中文hello")
	want := []string{"中", "文", "hello"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("basicTokenize = %v, want %v", got, want)
	}
}

// A word not in the vocabulary as a whole is split into the longest pieces
// that are, with "##" marking a continuation.
func TestWordPiecesSplitsSubwords(t *testing.T) {
	tok := newFixtureTokenizer(t)
	got := tok.wordPieces("playing")
	want := []int64{tok.vocab["play"], tok.vocab["##ing"]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("wordPieces = %v, want %v", got, want)
	}
}

// A word with no usable prefix is [UNK] rather than a wrong token.
func TestWordPiecesUnknownWord(t *testing.T) {
	tok := newFixtureTokenizer(t)
	got := tok.wordPieces("zzzz")
	if !reflect.DeepEqual(got, []int64{tok.unk}) {
		t.Fatalf("wordPieces = %v, want [%d] ([UNK])", got, tok.unk)
	}
}

// encode wraps the pieces in [CLS] ... [SEP], and "café" reaches the
// vocabulary's "cafe" entry.
func TestEncodeWrapsAndStripsAccents(t *testing.T) {
	tok := newFixtureTokenizer(t)
	enc := tok.encode("Café!")
	want := []int64{tok.cls, tok.vocab["cafe"], tok.vocab["!"], tok.sep}
	if !reflect.DeepEqual(enc.inputIDs, want) {
		t.Fatalf("inputIDs = %v, want %v", enc.inputIDs, want)
	}
	if len(enc.attentionMask) != len(want) || len(enc.tokenTypeIDs) != len(want) {
		t.Fatalf("mask/type lengths = %d/%d, want %d", len(enc.attentionMask), len(enc.tokenTypeIDs), len(want))
	}
	for i, m := range enc.attentionMask {
		if m != 1 {
			t.Fatalf("attentionMask[%d] = %d, want 1", i, m)
		}
	}
}

// A text longer than the model accepts is truncated, [SEP] included.
func TestEncodeTruncatesAtMaxTokens(t *testing.T) {
	tok := newFixtureTokenizer(t)
	enc := tok.encode(strings.Repeat("hello ", maxTokens+50))
	if len(enc.inputIDs) != maxTokens {
		t.Fatalf("inputIDs length = %d, want %d", len(enc.inputIDs), maxTokens)
	}
	if enc.inputIDs[len(enc.inputIDs)-1] != tok.sep {
		t.Fatalf("truncated sequence does not end with [SEP]")
	}
}
