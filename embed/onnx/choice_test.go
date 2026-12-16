package onnx_test

import (
	"strings"
	"testing"

	"github.com/johnewart/pyxis/embed/onnx"
)

/*
 * A model and its vocabulary are offered as a PAIR.
 *
 * Pointing a model at the wrong vocabulary is undetectable at runtime: it
 * loads, tokenizes wrongly, and returns plausible vectors that are quietly
 * worse. The pairing is made once in Choices so a deployment cannot assemble
 * a broken combination out of environment variables.
 */
func TestEveryChoiceIsCompleteAndVerifiable(t *testing.T) {
	choices := onnx.Choices()
	if len(choices) < 2 {
		t.Fatalf("got %d choices; the point of a list is that there is a choice", len(choices))
	}
	for _, c := range choices {
		// Fetchable means a URL AND a declared digest: a model file with
		// no digest is refused rather than loaded, so an entry without
		// one would be an option that always fails at boot.
		if !c.Model.Fetchable() {
			t.Errorf("model %q cannot be verified: URL %q SHA256 %q", c.Model.ID, c.Model.URL, c.Model.SHA256)
		}
		if !c.Vocab.Fetchable() {
			t.Errorf("vocabulary for %q cannot be verified: URL %q SHA256 %q", c.Model.ID, c.Vocab.URL, c.Vocab.SHA256)
		}
		if c.Model.Dimensions <= 0 {
			t.Errorf("model %q declares %d dimensions", c.Model.ID, c.Model.Dimensions)
		}
		// Pooling is part of the pairing for the same reason the
		// vocabulary is: the wrong one returns worse vectors and no
		// error. Empty is mean, which is a real answer, not a gap.
		switch c.Pooling {
		case "", onnx.PoolingMean, onnx.PoolingCLS:
		default:
			t.Errorf("model %q declares pooling %q, which this package cannot do", c.Model.ID, c.Pooling)
		}
		/*
		 * Pinned to a commit, never to main. resolve/main serves
		 * whatever the repository holds today, so a model can change
		 * underneath a deployment with nothing to notice -- which has
		 * already happened once here.
		 */
		for _, u := range []string{c.Model.URL, c.Vocab.URL} {
			if strings.Contains(u, "/resolve/main/") {
				t.Errorf("%q is pinned to main, so its bytes can change underneath a deployment: %s", c.Model.ID, u)
			}
		}
	}
}

/*
 * The LIBRARY default stays MiniLM, and stays first.
 *
 * Arcturus names nomic for itself (server/connect.go), which is the right
 * place for a product to make that trade: 547MB against 90MB, paid once per
 * cache. Flipping onnx.DefaultModel would make the same decision for every
 * host that embeds this package with zero options and never asked -- the
 * failure mode being a dependency upgrade that silently starts fetching half
 * a gigabyte on a cold start.
 */
func TestTheLibraryDefaultIsFirstAndUnchanged(t *testing.T) {
	first := onnx.Choices()[0]
	if first.Model.ID != onnx.DefaultModel.ID {
		t.Errorf("Choices()[0] is %q, want the default %q", first.Model.ID, onnx.DefaultModel.ID)
	}
	if first.Prefix != "" || first.QueryPrefix != "" {
		t.Errorf("the default declares prefixes %q/%q; MiniLM expects none", first.Prefix, first.QueryPrefix)
	}
}

/*
 * ModernBERT declares all four of the things that are wrong by default.
 *
 * It is the first model here that is not BERT-with-WordPiece, and every
 * assumption this package used to make silently is false for it: its
 * tokenizer is byte-level BPE over a tokenizer.json, its graph has no
 * token_type_ids, and its per-token output is called token_embeddings. The
 * first two are the dangerous ones -- the wrong tokenizer returns confident
 * nonsense -- so they are asserted rather than left to whoever adds the next
 * model to notice.
 */
func TestModernBERTDeclaresItsTokenizerAndGraph(t *testing.T) {
	c, ok := onnx.ChoiceByID("modernbert-embed-base")
	if !ok {
		t.Fatal("modernbert-embed-base is not offered")
	}
	if c.Tokenizer != onnx.TokenizerBPE {
		t.Errorf("tokenizer = %q, want %q: its vocabulary is a tokenizer.json, not a vocab.txt", c.Tokenizer, onnx.TokenizerBPE)
	}
	if c.Pooling != "" && c.Pooling != onnx.PoolingMean {
		t.Errorf("pooling = %q, want mean", c.Pooling)
	}
	for _, name := range c.InputNames {
		if name == "token_type_ids" {
			t.Error("ModernBERT is declared with token_type_ids, which its graph does not accept")
		}
	}
	if len(c.InputNames) == 0 {
		t.Error("ModernBERT must name its inputs; the BERT default feeds a tensor it does not have")
	}
	if c.OutputName == "" {
		t.Error("ModernBERT must name its output; it has no last_hidden_state")
	}
	// Its tokenizer file is not a WordPiece vocabulary, and nothing should
	// be able to pair it with one by accident.
	if c.Vocab.SHA256 == onnx.DefaultVocab.SHA256 {
		t.Error("ModernBERT is paired with the bert-base-uncased vocabulary; it needs its own tokenizer.json")
	}
}

/*
 * BGE pools on [CLS] and takes no task prefix.
 *
 * Both halves matter and both are silent when wrong. Mean-pooling it returns
 * a worse vector with no error; adding the "Represent this sentence for
 * searching relevant passages:" prefix its card mentions would apply a
 * short-query RETRIEVAL instruction to a classification task, which is the
 * mistake this repository has already made once, in the other direction.
 */
func TestBGEPoolsOnCLSWithNoPrefix(t *testing.T) {
	c, ok := onnx.ChoiceByID("bge-large-en-v1.5")
	if !ok {
		t.Fatal("bge-large-en-v1.5 is not offered")
	}
	if c.Pooling != onnx.PoolingCLS {
		t.Errorf("pooling = %q, want %q: BGE is trained on the [CLS] position", c.Pooling, onnx.PoolingCLS)
	}
	if c.Prefix != "" || c.QueryPrefix != "" {
		t.Errorf("BGE is offered with prefixes %q/%q; it expects none for classification", c.Prefix, c.QueryPrefix)
	}
	if c.Model.Dimensions != 1024 {
		t.Errorf("dimensions = %d, want 1024", c.Model.Dimensions)
	}
	// Its vocabulary is bert-base-uncased, the same bytes the default uses:
	// the reason this model runs on the existing WordPiece tokenizer.
	if c.Vocab.SHA256 != onnx.DefaultVocab.SHA256 {
		t.Errorf("bge's vocabulary digest %s differs from the default's %s; the WordPiece tokenizer may no longer fit",
			c.Vocab.SHA256, onnx.DefaultVocab.SHA256)
	}
}

/*
 * Nomic carries BOTH task prefixes, and they differ.
 *
 * It was trained with them and is measurably worse without them, and the
 * failure is silent: no error, just worse vectors. Equal prefixes are the
 * specific silent failure this asserts against -- that configuration scored
 * every purpose in arcturus's taxonomy at ~0.63 within 0.02 of each other,
 * which reads as a ranking and is noise. The prefixes travel with the weights
 * so no call site has to remember them.
 */
func TestNomicCarriesItsTaskPrefixes(t *testing.T) {
	c, ok := onnx.ChoiceByID("nomic-embed-text-v1.5")
	if !ok {
		t.Fatal("nomic-embed-text-v1.5 is not offered")
	}
	if c.Prefix == "" || c.QueryPrefix == "" {
		t.Errorf("nomic is offered with prefixes %q/%q; it is measurably worse missing either", c.Prefix, c.QueryPrefix)
	}
	if c.Prefix == c.QueryPrefix {
		t.Errorf("nomic's document and query prefixes are both %q; identical prefixes do not share a space, they move the whole space", c.Prefix)
	}
	if c.Model.Dimensions != 768 {
		t.Errorf("dimensions = %d, want 768 (native, not truncated)", c.Model.Dimensions)
	}
	/*
	 * Its vocabulary is bert-base-uncased, the same bytes the default
	 * uses. That is not a coincidence to tidy away: it is the reason this
	 * model runs on the existing WordPiece tokenizer at all, and if it
	 * ever stops being true the tokenizer assumption has broken.
	 */
	if c.Vocab.SHA256 != onnx.DefaultVocab.SHA256 {
		t.Errorf("nomic's vocabulary digest %s differs from the default's %s; "+
			"it no longer shares bert-base-uncased and the WordPiece tokenizer may not fit",
			c.Vocab.SHA256, onnx.DefaultVocab.SHA256)
	}
}

// An unknown name is a refusal, not a silent fallback: an operator who asked
// for one model and got another's numbers has no way to tell.
func TestChoiceByIDRejectsWhatThisBuildCannotRun(t *testing.T) {
	for _, name := range []string{"bge-m3", "Qwen3-Embedding-0.6B", ""} {
		if _, ok := onnx.ChoiceByID(name); ok {
			t.Errorf("ChoiceByID(%q) claims this build can run it", name)
		}
	}
	// Case and surrounding space are an operator's typing, not a different model.
	if _, ok := onnx.ChoiceByID("  Nomic-Embed-Text-v1.5 "); !ok {
		t.Error("ChoiceByID does not tolerate case or surrounding space")
	}
}
