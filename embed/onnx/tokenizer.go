/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// maxTokens is the sequence length BERT-family sentence encoders accept.
// Anything longer is truncated.
const maxTokens = 512

const (
	clsToken  = "[CLS]"
	sepToken  = "[SEP]"
	unkToken  = "[UNK]"
	padToken  = "[PAD]"
	wordPiece = "##"
)

// tokenizer is a WordPiece tokenizer over a BERT vocabulary file: one token
// per line, the line number being the token's ID.
type tokenizer struct {
	vocab map[string]int64
	cls   int64
	sep   int64
	unk   int64
	pad   int64
}

// newTokenizer reads a vocabulary file (one token per line).
func newTokenizer(vocabPath string) (*tokenizer, error) {
	f, err := os.Open(vocabPath)
	if err != nil {
		return nil, fmt.Errorf("onnx: opening the vocabulary %s: %w", vocabPath, err)
	}
	defer func() {
		_ = f.Close()
	}()

	vocab := make(map[string]int64, 32000)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var id int64
	for sc.Scan() {
		token := strings.TrimRight(sc.Text(), "\r\n")
		if _, seen := vocab[token]; !seen {
			vocab[token] = id
		}
		id++
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("onnx: reading the vocabulary %s: %w", vocabPath, err)
	}

	t := &tokenizer{vocab: vocab}
	for _, p := range []struct {
		name string
		into *int64
	}{{clsToken, &t.cls}, {sepToken, &t.sep}, {unkToken, &t.unk}, {padToken, &t.pad}} {
		v, ok := vocab[p.name]
		if !ok {
			return nil, fmt.Errorf("onnx: vocabulary %s has no %s token", vocabPath, p.name)
		}
		*p.into = v
	}
	return t, nil
}

// padID is the id used for padding positions, which the attention mask
// always covers. See textEncoder.
func (t *tokenizer) padID() int64 { return t.pad }

var _ textEncoder = (*tokenizer)(nil)

// encoded is one tokenized text: the three inputs a BERT encoder takes.
type encoded struct {
	inputIDs      []int64
	attentionMask []int64
	tokenTypeIDs  []int64
}

// encode tokenizes one text into [CLS] ... [SEP], truncated to maxTokens.
func (t *tokenizer) encode(text string) encoded {
	ids := make([]int64, 0, 32)
	ids = append(ids, t.cls)
	for _, word := range basicTokenize(text) {
		if len(ids) >= maxTokens-1 {
			break
		}
		for _, id := range t.wordPieces(word) {
			if len(ids) >= maxTokens-1 {
				break
			}
			ids = append(ids, id)
		}
	}
	ids = append(ids, t.sep)

	e := encoded{
		inputIDs:      ids,
		attentionMask: make([]int64, len(ids)),
		tokenTypeIDs:  make([]int64, len(ids)),
	}
	for i := range e.attentionMask {
		e.attentionMask[i] = 1
	}
	return e
}

// wordPieces splits one word greedily, longest piece first, falling back to
// [UNK] when no prefix is in the vocabulary.
func (t *tokenizer) wordPieces(word string) []int64 {
	runes := []rune(word)
	if len(runes) > 100 {
		return []int64{t.unk}
	}
	var out []int64
	start := 0
	for start < len(runes) {
		end := len(runes)
		found := int64(-1)
		for end > start {
			piece := string(runes[start:end])
			if start > 0 {
				piece = wordPiece + piece
			}
			if id, ok := t.vocab[piece]; ok {
				found = id
				break
			}
			end--
		}
		if found < 0 {
			return []int64{t.unk}
		}
		out = append(out, found)
		start = end
	}
	return out
}

// basicTokenize does what BERT's uncased basic tokenizer does: NFD-normalize
// and drop combining marks, so "café" becomes "cafe" and matches the uncased
// vocabulary; lower-case; split on whitespace; and make each punctuation
// character and each CJK character a token of its own.
func basicTokenize(text string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(norm.NFD.String(text)) {
		switch {
		case unicode.Is(unicode.Mn, r):
			// An accent dropped by the uncased pipeline.
		case unicode.IsSpace(r):
			flush()
		case isCJK(r):
			flush()
			out = append(out, string(r))
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			cur.WriteRune(r)
		default:
			flush()
			out = append(out, string(r))
		}
	}
	flush()
	return out
}

// isCJK reports whether r is in one of the CJK blocks BERT's basic tokenizer
// surrounds with whitespace, making every such character its own token.
func isCJK(r rune) bool {
	switch {
	case r >= 0x4E00 && r <= 0x9FFF,
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x20000 && r <= 0x2A6DF,
		r >= 0x2A700 && r <= 0x2B73F,
		r >= 0x2B740 && r <= 0x2B81F,
		r >= 0x2B820 && r <= 0x2CEAF,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0x2F800 && r <= 0x2FA1F:
		return true
	}
	return false
}
