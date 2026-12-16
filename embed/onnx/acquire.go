/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

// Package onnx implements embed.Embedder with a local ONNX model run in
// process by onnxruntime.
//
// It is part of the root pyxis module, which therefore requires
// onnxruntime_go; a host that only wants embed.Hashing simply does not import
// this package, and so never links it or the runtime.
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
	"time"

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

/*
 * nomicRevision is the HuggingFace commit nomic-embed-text-v1.5 is fetched
 * from, pinned for the same reason modelRevision is: resolve/main serves
 * whatever the repository holds today.
 */
const nomicRevision = "e9b6763023c676ca8431644204f50c2b100d9aab"

/*
 * NomicEmbedTextV15 is nomic-embed-text-v1.5, 768 dimensions.
 *
 * It runs on this package's existing tokenizer, which is not a given and is
 * the reason it is the second model offered rather than a bigger one: its
 * vocabulary is bert-base-uncased WordPiece, byte for byte the same file
 * DefaultVocab names -- same size, same SHA256 -- so nothing about tokenizing
 * changes. Models whose tokenizer is SentencePiece or BPE (BGE-M3,
 * Qwen3-Embedding) need a tokenizer this package does not have, whatever a
 * dropdown offers.
 *
 * It costs six times the download: 547MB against MiniLM's 90MB. That is the
 * trade being offered, not a detail -- a first run on a cold cache pays it.
 *
 * The SHA256 is HuggingFace's LFS object id for this path at nomicRevision
 * (the x-linked-etag), as for DefaultModel.
 */
var NomicEmbedTextV15 = embed.Model{
	ID:         "nomic-embed-text-v1.5",
	Dimensions: 768,
	URL:        "https://huggingface.co/nomic-ai/nomic-embed-text-v1.5/resolve/" + nomicRevision + "/onnx/model.onnx",
	SHA256:     "147d5aa88c2101237358e17796cf3a227cead1ec304ec34b465bb08e9d952965",
	SizeBytes:  547310275,
	Note:       "Nomic Embed Text v1.5, 768-dimensional sentence embeddings. Expects a task prefix.",
}

/*
 * NomicEmbedTextV15Vocab is the WordPiece vocabulary that goes with it.
 *
 * The same bytes as DefaultVocab -- identical digest -- but named and fetched
 * from nomic's own revision rather than aliased to MiniLM's entry. Two
 * reasons: the provenance stays honest if either repository ever ships a
 * different vocabulary, and the cache is keyed per entry, so a shared one
 * would couple the two models' cache lifetimes for the sake of 231KB.
 */
var NomicEmbedTextV15Vocab = embed.Model{
	ID:        "nomic-embed-text-v1.5-vocab",
	URL:       "https://huggingface.co/nomic-ai/nomic-embed-text-v1.5/resolve/" + nomicRevision + "/vocab.txt",
	SHA256:    "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3",
	Note:      "WordPiece vocabulary for nomic-embed-text-v1.5 (bert-base-uncased).",
	SizeBytes: 231508,
}

/*
 * bgeRevision is the HuggingFace commit bge-large-en-v1.5 is fetched from,
 * pinned like the others.
 */
const bgeRevision = "d4aa6901d3a41ba39fb536a557fa166f842b0e09"

/*
 * BGELargeEnV15 is bge-large-en-v1.5, 1024 dimensions, [CLS]-pooled.
 *
 * It is here because it pools differently from everything above it, which is
 * the whole reason Pooling exists: a model this package would previously have
 * mean-pooled into mediocrity.
 *
 * It is also BIG: 1.2 GiB of fp32 weights, against nomic's 521 MiB and
 * MiniLM's 86 MiB. That is the trade on offer, and whether its 1024
 * dimensions earn it is a question for cmd/arcturus-purposecal rather than
 * for a model card.
 *
 * BGE wants NO task prefix for classification; the "Represent this sentence
 * for searching relevant passages:" prefix its card mentions is for
 * short-query retrieval only, which is not what this is.
 */
var BGELargeEnV15 = embed.Model{
	ID:         "bge-large-en-v1.5",
	Dimensions: 1024,
	URL:        "https://huggingface.co/BAAI/bge-large-en-v1.5/resolve/" + bgeRevision + "/onnx/model.onnx",
	SHA256:     "69ed3f810d3b6d13f70dff9ca89966f39c0a0e877fb88211be7bcc070df2a2ce",
	SizeBytes:  1336854281,
	Note:       "BAAI BGE Large EN v1.5, 1024-dimensional sentence embeddings, [CLS] pooling, no task prefix.",
}

/*
 * BGELargeEnV15Vocab is its vocabulary: bert-base-uncased again, verified
 * byte-identical to DefaultVocab (same size, same digest), which is why the
 * existing WordPiece tokenizer runs this model unchanged.
 */
var BGELargeEnV15Vocab = embed.Model{
	ID:        "bge-large-en-v1.5-vocab",
	URL:       "https://huggingface.co/BAAI/bge-large-en-v1.5/resolve/" + bgeRevision + "/vocab.txt",
	SHA256:    "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3",
	Note:      "WordPiece vocabulary for bge-large-en-v1.5 (bert-base-uncased).",
	SizeBytes: 231508,
}

/*
 * gteRevision is the HuggingFace commit gte-large-en-v1.5 is fetched from.
 */
const gteRevision = "64398e609b86432f369a09219c102a3eaa1d3c9e"

/*
 * GTELargeEnV15 is gte-large-en-v1.5, 1024 dimensions, [CLS]-pooled.
 *
 * Alibaba's encoder, and the largest download offered here: 1.6 GiB. Like
 * BGE it takes no task prefix and pools on [CLS]; unlike BGE its backbone is
 * a modified BERT with rotary embeddings, which changes nothing this package
 * does -- the ONNX graph still takes the same token tensors and still returns
 * per-token hidden states.
 *
 * Its vocabulary is bert-base-uncased, verified byte-identical to
 * DefaultVocab.
 */
var GTELargeEnV15 = embed.Model{
	ID:         "gte-large-en-v1.5",
	Dimensions: 1024,
	URL:        "https://huggingface.co/Alibaba-NLP/gte-large-en-v1.5/resolve/" + gteRevision + "/onnx/model.onnx",
	SHA256:     "9052c26e0ffaa4f2016f91236d9536b28ec5748100d8f4e5e5881cc59e7cf910",
	SizeBytes:  1745599590,
	Note:       "Alibaba GTE Large EN v1.5, 1024-dimensional sentence embeddings, [CLS] pooling, no task prefix.",
}

// GTELargeEnV15Vocab is its vocabulary: bert-base-uncased again.
var GTELargeEnV15Vocab = embed.Model{
	ID:        "gte-large-en-v1.5-vocab",
	URL:       "https://huggingface.co/Alibaba-NLP/gte-large-en-v1.5/resolve/" + gteRevision + "/vocab.txt",
	SHA256:    "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3",
	Note:      "WordPiece vocabulary for gte-large-en-v1.5 (bert-base-uncased).",
	SizeBytes: 231508,
}

/*
 * modernBERTRevision is the HuggingFace commit modernbert-embed-base is
 * fetched from.
 */
const modernBERTRevision = "d556a88e332558790b210f7bdbe87da2fa94a8d8"

/*
 * ModernBERTEmbedBase is nomic-ai/modernbert-embed-base, 768 dimensions,
 * mean-pooled, byte-level BPE.
 *
 * The first model here that is NOT a BERT-with-WordPiece. It is the reason
 * TokenizerBPE exists: its vocabulary is a 50k-entry tokenizer.json, so no
 * amount of configuration would have let the WordPiece tokenizer run it.
 *
 * 569 MiB, between nomic's 521 and BGE's 1274, and its graph takes only
 * input_ids and attention_mask -- ModernBERT has no token_type_ids at all,
 * which is why InputNames is set rather than left to the BERT default.
 *
 * It takes nomic's task prefixes, being from the same authors.
 */
var ModernBERTEmbedBase = embed.Model{
	ID:         "modernbert-embed-base",
	Dimensions: 768,
	URL:        "https://huggingface.co/nomic-ai/modernbert-embed-base/resolve/" + modernBERTRevision + "/onnx/model.onnx",
	SHA256:     "3b9dbe455b29fa24f50e7aa7c3ae923b0ad08ea87530cf2fe8e28ebc57a6ddc7",
	SizeBytes:  596492399,
	Note:       "Nomic ModernBERT Embed Base, 768-dimensional sentence embeddings, mean pooling, byte-level BPE, task prefixes.",
}

// ModernBERTEmbedBaseTokenizer is its tokenizer.json: byte-level BPE with an
// NFC normalizer, not a WordPiece vocabulary.
var ModernBERTEmbedBaseTokenizer = embed.Model{
	ID:        "modernbert-embed-base-tokenizer",
	URL:       "https://huggingface.co/nomic-ai/modernbert-embed-base/resolve/" + modernBERTRevision + "/tokenizer.json",
	SHA256:    "6c8aaa9a542084f2457eab775d4eeb51f92a70c0fd9de28d5edb0ddec3c08d30",
	Note:      "Byte-level BPE tokenizer for modernbert-embed-base.",
	SizeBytes: 3583228,
}

/*
 * Choice is one embedding model this build can run, with everything needed to
 * run it: the weights, the vocabulary they were trained against, and any text
 * prefix the model expects.
 *
 * It exists so callers choose a MODEL rather than assembling one out of five
 * environment variables that must agree. A mismatched vocabulary is not a
 * configuration error anything can detect -- the model loads, tokenizes
 * wrongly, and returns plausible vectors that are quietly worse -- so the
 * pairing is made here once and offered as a unit.
 */
type Choice struct {
	Model embed.Model
	Vocab embed.Model
	// Prefix is prepended to the things being searched THROUGH, for
	// models trained with task prefixes. Empty for models that expect
	// none.
	Prefix string
	// QueryPrefix is prepended to the thing being searched WITH. Empty
	// for models that expect none, and for models whose two sides are
	// not distinguished.
	QueryPrefix string
	// Pooling is how this model's token outputs become one vector. Empty
	// means PoolingMean. It belongs with the weights for the same reason
	// the vocabulary does: the wrong one is silently worse rather than an
	// error.
	Pooling Pooling
	// Tokenizer is how Vocab is read. Empty means TokenizerWordPiece, and
	// then Vocab is a vocab.txt; TokenizerBPE makes it a tokenizer.json.
	Tokenizer Tokenizer
	// InputNames are the tensors this model's graph asks for, when they
	// are not the BERT trio. ModernBERT takes no token_type_ids, and
	// feeding it one is an error from onnxruntime, not a silent wrong
	// answer -- but it is still the model's property, so it lives here.
	InputNames []string
	/*
	 * OutputName is the tensor to read, when it is not
	 * last_hidden_state.
	 *
	 * A sentence-transformers export names its per-token output
	 * token_embeddings and also offers a pre-pooled sentence_embedding.
	 * This package wants the per-token one: it pools and normalizes
	 * itself, so every model goes through the same arithmetic rather
	 * than trusting each exporter's idea of pooling.
	 */
	OutputName string
}

/*
 * Choices lists the models this build can run, default first.
 *
 * Only models that work with this package's WordPiece tokenizer and one of
 * its pooling strategies appear. A model needing a SentencePiece or BPE
 * tokenizer (BGE-M3, arctic-embed-v2, ModernBERT) or last-token pooling with
 * left padding (Qwen3-Embedding) is not a configuration option; it is
 * unimplemented, and offering it in a list would be a promise this package
 * cannot keep.
 */
func Choices() []Choice {
	return []Choice{
		{Model: DefaultModel, Vocab: DefaultVocab},
		/*
		 * Nomic was trained with task prefixes and is measurably worse
		 * without one, and worse again with the WRONG one.
		 *
		 * It carried search_document on both sides until arcturus
		 * measured it: the taxonomy's guidance and the request are both
		 * descriptions, so both looked like documents. The numbers said
		 * otherwise -- every purpose scored ~0.63 with a 0.02 spread
		 * across five unrelated ones, where MiniLM had spread 0.05 on
		 * the same request. Identical prefixes do not share a space,
		 * they just move the whole space. The asymmetry is the
		 * mechanism, so the query side is named here too, and a caller
		 * picks a side by calling Embed or EmbedQuery.
		 */
		{
			Model:       NomicEmbedTextV15,
			Vocab:       NomicEmbedTextV15Vocab,
			Prefix:      "search_document: ",
			QueryPrefix: "search_query: ",
		},
		/*
		 * BGE takes no task prefix and pools on [CLS]. Mean-pooling it
		 * would load, run, and return worse vectors with nothing to
		 * show for it, which is why pooling is declared here beside the
		 * weights rather than chosen by whoever constructs the
		 * embedder.
		 */
		{
			Model:   BGELargeEnV15,
			Vocab:   BGELargeEnV15Vocab,
			Pooling: PoolingCLS,
		},
		// GTE, same shape as BGE: [CLS], no prefix, bert-base-uncased.
		{
			Model:   GTELargeEnV15,
			Vocab:   GTELargeEnV15Vocab,
			Pooling: PoolingCLS,
		},
		/*
		 * ModernBERT: byte-level BPE, mean pooling, nomic's task
		 * prefixes, and no token_type_ids. Every one of those four is
		 * declared here because every one of them is wrong by default.
		 */
		{
			Model:       ModernBERTEmbedBase,
			Vocab:       ModernBERTEmbedBaseTokenizer,
			Tokenizer:   TokenizerBPE,
			Pooling:     PoolingMean,
			Prefix:      "search_document: ",
			QueryPrefix: "search_query: ",
			InputNames:  []string{"input_ids", "attention_mask"},
			OutputName:  "token_embeddings",
		},
	}
}

// ChoiceByID returns the named model, or false when this build cannot run it.
func ChoiceByID(id string) (Choice, bool) {
	for _, c := range Choices() {
		if strings.EqualFold(strings.TrimSpace(id), c.Model.ID) {
			return c, true
		}
	}
	return Choice{}, false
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

	sum, err := downloadTo(ctx, tmp, m.URL, m.ID)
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

/*
 * Progress, when set, is told how a model download is going: the model's id,
 * bytes so far, and the total when the server declares one (0 when it does
 * not).
 *
 * A HOOK rather than a log line, because this package has no business
 * choosing a logger: llmd has llmdlog, arcturus writes to stderr, and a test
 * wants neither. The host that knows how it reports things supplies it.
 *
 * It exists because the second model is 547MB. A cold start fetching that
 * synchronously, silently, looks exactly like a hang -- and the one before it
 * was 90MB, which was slow enough to notice but short enough to outlast. It
 * is called from the download goroutine, so an implementation must be cheap
 * and must not block.
 */
var Progress func(modelID string, done, total int64)

// progressEvery bounds how often Progress is called: often enough that a
// stalled download is visibly stalled, rarely enough that a fast one does not
// flood a log.
const progressEvery = 2 * time.Second

/*
 * progressWriter reports throughput as bytes pass through it.
 *
 * Wrapped around the hash and file writers rather than the HTTP body, so what
 * is reported is what has actually been WRITTEN and hashed -- a count taken
 * from the reader can run ahead of the disk and report a download complete
 * while the last buffer is still in flight.
 */
type progressWriter struct {
	modelID string
	total   int64
	done    int64
	last    time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if Progress == nil {
		return len(b), nil
	}
	if now := time.Now(); now.Sub(p.last) >= progressEvery {
		p.last = now
		Progress(p.modelID, p.done, p.total)
	}
	return len(b), nil
}

// downloadTo copies the body at url into w, returning its lower-case hex
// SHA256.
func downloadTo(ctx context.Context, w io.Writer, url, modelID string) (string, error) {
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
	// ContentLength is -1 when the server declares no length; report 0 so a
	// reader is never shown a negative total.
	total := resp.ContentLength
	if total < 0 {
		total = 0
	}
	pw := &progressWriter{modelID: modelID, total: total, last: time.Now()}
	if Progress != nil {
		// Say it has STARTED, before any bytes land. The whole point is
		// that a silent 547MB fetch is indistinguishable from a hang, and
		// the first interval has not elapsed yet.
		Progress(modelID, 0, total)
	}
	if _, err := io.Copy(io.MultiWriter(w, h, pw), resp.Body); err != nil {
		return "", fmt.Errorf("reading the body: %w", err)
	}
	if Progress != nil {
		Progress(modelID, pw.done, total)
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
