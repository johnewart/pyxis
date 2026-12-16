/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

/*
 * Byte-level BPE, the tokenizer the GPT-2 lineage uses and that
 * ModernBERT-family embedders inherit.
 *
 * It exists because WordPiece is not enough any more: every model this
 * package could run had to share bert-base-uncased, which ruled out the
 * entire ModernBERT and Qwen line regardless of how good they are. A
 * tokenizer is not a detail a model can be approximated through -- feed a
 * model the wrong token ids and it returns vectors, politely, that mean
 * nothing.
 *
 * Two properties make this one safe to implement here rather than bind to a
 * C++ library. It is LOSSLESS: every byte maps to a symbol, so encode and
 * decode round-trip exactly, which is a correctness check the WordPiece
 * tokenizer cannot offer (it destroys case and accents by design). And it is
 * DETERMINISTIC: merges are applied in a fixed rank order with no scores or
 * search, so there is one right answer for a given vocabulary.
 */

// bpeTokenizer tokenizes with byte-level BPE, loaded from a HuggingFace
// tokenizer.json.
type bpeTokenizer struct {
	vocab   map[string]int64
	decoder map[int64]string
	// ranks is merge rank by joined pair ("Ġt he"); lower merges first.
	ranks map[string]int
	cls   int64
	sep   int64
	pad   int64
	unk   int64
	// hasSpecials says whether this vocabulary brackets a sequence with
	// [CLS]/[SEP] at all. Some byte-level models do not.
	hasSpecials bool
}

/*
 * tokenizerJSON is the part of a HuggingFace tokenizer.json this package
 * reads.
 *
 * Deliberately a small subset. The file also describes normalizers,
 * post-processors and decoders as data, and honouring all of it would be
 * reimplementing the tokenizers library. What is read here is what byte-level
 * BPE needs; anything else in the file is ignored, which is safe only because
 * loadBPE REFUSES a file whose model type is not BPE rather than quietly
 * treating it as one.
 */
type tokenizerJSON struct {
	AddedTokens []struct {
		ID      int64  `json:"id"`
		Content string `json:"content"`
		Special bool   `json:"special"`
	} `json:"added_tokens"`
	Model struct {
		Type   string           `json:"type"`
		Vocab  map[string]int64 `json:"vocab"`
		Merges json.RawMessage  `json:"merges"`
		UnkTok *string          `json:"unk_token"`
	} `json:"model"`
}

var _ textEncoder = (*bpeTokenizer)(nil)

// loadBPE reads a tokenizer.json.
func loadBPE(path string) (*bpeTokenizer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("onnx: opening the tokenizer %s: %w", path, err)
	}
	var doc tokenizerJSON
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("onnx: parsing the tokenizer %s: %w", path, err)
	}
	if !strings.EqualFold(doc.Model.Type, "BPE") {
		return nil, fmt.Errorf("onnx: tokenizer %s is a %q model; this package reads BPE", path, doc.Model.Type)
	}
	if len(doc.Model.Vocab) == 0 {
		return nil, fmt.Errorf("onnx: tokenizer %s has an empty vocabulary", path)
	}

	merges, err := parseMerges(doc.Model.Merges)
	if err != nil {
		return nil, fmt.Errorf("onnx: tokenizer %s: %w", path, err)
	}

	t := &bpeTokenizer{
		vocab:   doc.Model.Vocab,
		decoder: make(map[int64]string, len(doc.Model.Vocab)),
		ranks:   make(map[string]int, len(merges)),
		cls:     -1, sep: -1, pad: -1, unk: -1,
	}
	for token, id := range doc.Model.Vocab {
		t.decoder[id] = token
	}
	for rank, m := range merges {
		t.ranks[m] = rank
	}

	/*
	 * Special tokens come from added_tokens, by CONTENT.
	 *
	 * Their ids are not conventional across models -- ModernBERT's [CLS]
	 * is 50281, BERT's is 101 -- so they are looked up rather than
	 * assumed, and a vocabulary without them is not an error: a model
	 * that does not bracket its sequences simply has none, and encode
	 * then adds none.
	 */
	for _, a := range doc.AddedTokens {
		switch a.Content {
		case clsToken, "<s>":
			t.cls, t.hasSpecials = a.ID, true
		case sepToken, "</s>":
			t.sep, t.hasSpecials = a.ID, true
		case padToken, "<pad>":
			t.pad = a.ID
		case unkToken, "<unk>":
			t.unk = a.ID
		}
		t.decoder[a.ID] = a.Content
	}
	if t.pad < 0 {
		// Padding only ever occupies masked positions, so which id it is
		// cannot change an output -- but it must be a real id, not a
		// guess that might index outside the embedding table.
		t.pad = 0
	}
	return t, nil
}

/*
 * parseMerges reads the merge list, which comes in two shapes.
 *
 * Older files write "Ġ t" as one string; files written by newer tokenizers
 * versions write ["Ġ", "t"]. Both are current in the wild, and guessing wrong
 * produces a tokenizer with no merges at all -- which still runs, emitting
 * one token per byte, and would be caught only by a model behaving oddly.
 */
func parseMerges(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("the tokenizer declares no merges")
	}
	var asStrings []string
	if err := json.Unmarshal(raw, &asStrings); err == nil {
		return asStrings, nil
	}
	var asPairs [][]string
	if err := json.Unmarshal(raw, &asPairs); err != nil {
		return nil, fmt.Errorf("the merge list is neither strings nor pairs: %w", err)
	}
	out := make([]string, 0, len(asPairs))
	for i, p := range asPairs {
		if len(p) != 2 {
			return nil, fmt.Errorf("merge %d has %d parts, want 2", i, len(p))
		}
		out = append(out, p[0]+" "+p[1])
	}
	return out, nil
}

/*
 * byteToRune maps each of the 256 byte values to a printable rune, as GPT-2
 * does.
 *
 * The point is that a BPE vocabulary is a map of STRINGS, so every byte needs
 * a character that survives a round trip through text: bytes that are already
 * printable ASCII keep their own character, and the rest are shifted into an
 * unused Unicode range. This is why a space is "Ġ" in these vocabularies.
 */
var byteToRune, runeToByte = func() (map[byte]rune, map[rune]byte) {
	toRune := make(map[byte]rune, 256)
	toByte := make(map[rune]byte, 256)
	next := rune(256)
	for b := 0; b < 256; b++ {
		printable := (b >= '!' && b <= '~') || (b >= 0xA1 && b <= 0xAC) || (b >= 0xAE && b <= 0xFF)
		var r rune
		if printable {
			r = rune(b)
		} else {
			r = next
			next++
		}
		toRune[byte(b)] = r
		toByte[r] = byte(b)
	}
	return toRune, toByte
}()

// encode tokenizes one text, bracketed with the model's special tokens when
// it has them, truncated to maxTokens.
func (t *bpeTokenizer) encode(text string) encoded {
	ids := make([]int64, 0, 32)
	limit := maxTokens
	if t.hasSpecials {
		ids = append(ids, t.cls)
		limit = maxTokens - 1
	}
	/*
	 * NFC first, as these tokenizer.json files specify.
	 *
	 * Composed and decomposed forms of the same text are different BYTES
	 * -- "é" is one rune or two -- and a byte-level tokenizer gives them
	 * different ids. Skipping this would tokenize the same word two ways
	 * depending on where the text came from, with nothing to show for it.
	 */
	for _, chunk := range preTokenize(norm.NFC.String(text)) {
		if len(ids) >= limit {
			break
		}
		for _, piece := range t.bpe(chunk) {
			if len(ids) >= limit {
				break
			}
			id, ok := t.vocab[piece]
			if !ok {
				if t.unk < 0 {
					// Unreachable for a well-formed byte-level
					// vocabulary, which covers all 256 bytes.
					continue
				}
				id = t.unk
			}
			ids = append(ids, id)
		}
	}
	if t.hasSpecials {
		ids = append(ids, t.sep)
	}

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

func (t *bpeTokenizer) padID() int64 { return t.pad }

// decode turns ids back into text. It exists for the round-trip test, which
// is the only strong correctness check available without a reference
// implementation to compare against: byte-level BPE is lossless, so anything
// that does not come back unchanged is wrong.
func (t *bpeTokenizer) decode(ids []int64) string {
	var bytes []byte
	for _, id := range ids {
		piece, ok := t.decoder[id]
		if !ok {
			continue
		}
		if id == t.cls || id == t.sep {
			continue
		}
		for _, r := range piece {
			b, ok := runeToByte[r]
			if !ok {
				// Not a byte-level symbol (an added token's literal
				// text): take its bytes as they are.
				bytes = append(bytes, []byte(string(r))...)
				continue
			}
			bytes = append(bytes, b)
		}
	}
	return string(bytes)
}

/*
 * bpe merges one pre-token into vocabulary pieces.
 *
 * Repeatedly joins the adjacent pair with the lowest merge rank, which is the
 * definition of BPE rather than an optimisation of it: the rank order IS the
 * tokenizer, and applying merges in any other order yields different, wrong
 * tokens.
 */
func (t *bpeTokenizer) bpe(chunk string) []string {
	symbols := make([]string, 0, len(chunk))
	for i := 0; i < len(chunk); i++ {
		symbols = append(symbols, string(byteToRune[chunk[i]]))
	}
	if len(symbols) < 2 {
		return symbols
	}

	for {
		bestRank, bestAt := -1, -1
		for i := 0; i+1 < len(symbols); i++ {
			rank, ok := t.ranks[symbols[i]+" "+symbols[i+1]]
			if !ok {
				continue
			}
			if bestAt < 0 || rank < bestRank {
				bestRank, bestAt = rank, i
			}
		}
		if bestAt < 0 {
			return symbols
		}
		merged := append([]string{}, symbols[:bestAt]...)
		merged = append(merged, symbols[bestAt]+symbols[bestAt+1])
		merged = append(merged, symbols[bestAt+2:]...)
		symbols = merged
		if len(symbols) == 1 {
			return symbols
		}
	}
}

/*
 * preTokenize splits text the way GPT-2's pattern does, by hand.
 *
 * By hand because that pattern needs a lookahead -- `\s+(?!\S)`, "whitespace
 * not followed by a non-space" -- and Go's regexp is RE2, which has no
 * lookahead by design. Approximating it with a simpler pattern would split
 * trailing whitespace differently, which changes the tokens, which changes
 * the vectors, silently.
 *
 * The rules, in order: contractions; an optional single leading space then
 * letters; the same for digits; the same for other non-space characters; and
 * runs of whitespace, where a run followed by more text keeps its last space
 * for the next chunk, because in these vocabularies a leading space is part
 * of the word that follows it.
 */
func preTokenize(text string) []string {
	runes := []rune(text)
	var out []string
	for i := 0; i < len(runes); {
		if n := contraction(runes[i:]); n > 0 {
			out = append(out, string(runes[i:i+n]))
			i += n
			continue
		}

		start := i
		// An optional single leading space belongs to the chunk after it.
		if runes[i] == ' ' && i+1 < len(runes) && !unicode.IsSpace(runes[i+1]) {
			i++
		}
		switch {
		case i < len(runes) && unicode.IsLetter(runes[i]):
			for i < len(runes) && unicode.IsLetter(runes[i]) {
				i++
			}
		case i < len(runes) && unicode.IsDigit(runes[i]):
			for i < len(runes) && unicode.IsDigit(runes[i]) {
				i++
			}
		case i < len(runes) && !unicode.IsSpace(runes[i]):
			for i < len(runes) && !unicode.IsSpace(runes[i]) && !unicode.IsLetter(runes[i]) && !unicode.IsDigit(runes[i]) {
				i++
			}
		default:
			// A whitespace run. It keeps its last character for the
			// chunk that follows, unless the run ends the text.
			for i < len(runes) && unicode.IsSpace(runes[i]) {
				i++
			}
			if i < len(runes) && i-1 > start {
				i--
			}
		}
		if i == start {
			// No rule consumed anything: take one rune rather than
			// loop forever on something unforeseen.
			i++
		}
		out = append(out, string(runes[start:i]))
	}
	return out
}

// contractions are split off whole, as GPT-2's pattern does.
var contractions = []string{"'s", "'t", "'re", "'ve", "'m", "'ll", "'d"}

func init() {
	// Longest first, so 'll is never matched as 'l plus l.
	sort.Slice(contractions, func(i, j int) bool { return len(contractions[i]) > len(contractions[j]) })
}

func contraction(runes []rune) int {
	if len(runes) == 0 || runes[0] != '\'' {
		return 0
	}
	s := string(runes)
	for _, c := range contractions {
		if strings.HasPrefix(s, c) {
			return len([]rune(c))
		}
	}
	return 0
}
