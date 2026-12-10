/*
 * Copyright 2026 John Ewart <john@johnewart.net>
 */

package onnx

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"

	"github.com/johnewart/pyxis/embed"
	ort "github.com/yalue/onnxruntime_go"
)

// Options configures an Embedder.
type Options struct {
	// Model is the ONNX model to run. Zero means DefaultModel.
	Model embed.Model
	// Vocab is the WordPiece vocabulary that goes with Model. Zero means
	// DefaultVocab.
	Vocab embed.Model
	// CacheDir is where model files are kept and downloaded into; the llmd
	// binary passes LLMD_EMBEDDING_CACHE_DIR.
	CacheDir string
	// SharedLibraryPath is the onnxruntime shared library to load. Empty
	// uses ONNXRUNTIME_LIB_PATH, and then whatever onnxruntime_go's
	// default is for the platform.
	SharedLibraryPath string
	// InputNames and OutputName override the model's tensor names. Empty
	// uses the BERT-family defaults. Every name in InputNames must be one
	// this package knows how to fill (input_ids, attention_mask,
	// token_type_ids); New refuses any other name rather than feeding the
	// model a tensor it did not ask for.
	InputNames []string
	OutputName string
}

// Embedder embeds texts with a local ONNX sentence encoder. It is safe for
// concurrent use: one inference runs at a time.
type Embedder struct {
	model     embed.Model
	tok       *tokenizer
	outName   string
	inNames   []string
	mu        sync.Mutex
	session   *ort.DynamicAdvancedSession
	closeOnce sync.Once
}

// The tensor names this package knows how to fill.
const (
	inputIDsName      = "input_ids"
	attentionMaskName = "attention_mask"
	tokenTypeIDsName  = "token_type_ids"
)

// initEnv guards onnxruntime's process-wide environment, which is initialized
// once per process.
var initEnv struct {
	sync.Mutex
	done bool
	err  error
}

var _ embed.Embedder = (*Embedder)(nil)

// New downloads (if needed), verifies and loads the model, returning an
// Embedder ready to use. The caller closes it.
func New(ctx context.Context, opts Options) (*Embedder, error) {
	model := opts.Model
	if model.ID == "" {
		model = DefaultModel
	}
	vocab := opts.Vocab
	if vocab.ID == "" {
		vocab = DefaultVocab
	}
	if model.Dimensions <= 0 {
		return nil, fmt.Errorf("onnx: model %q declares %d dimensions; it must declare a positive vector width", model.ID, model.Dimensions)
	}

	modelPath, err := EnsureModel(ctx, model, opts.CacheDir)
	if err != nil {
		return nil, fmt.Errorf("onnx: acquiring the model: %w", err)
	}
	vocabPath, err := EnsureModel(ctx, vocab, opts.CacheDir)
	if err != nil {
		return nil, fmt.Errorf("onnx: acquiring the vocabulary: %w", err)
	}

	tok, err := newTokenizer(vocabPath)
	if err != nil {
		return nil, fmt.Errorf("onnx: loading the tokenizer for model %q: %w", model.ID, err)
	}

	if err := initRuntime(opts.SharedLibraryPath); err != nil {
		return nil, fmt.Errorf("onnx: initializing onnxruntime for model %q: %w", model.ID, err)
	}

	inNames := opts.InputNames
	if len(inNames) == 0 {
		inNames = []string{inputIDsName, attentionMaskName, tokenTypeIDsName}
	}
	for _, name := range inNames {
		switch name {
		case inputIDsName, attentionMaskName, tokenTypeIDsName:
		default:
			return nil, fmt.Errorf("onnx: model %q asks for input %q, which this package cannot fill; it fills %s, %s and %s", model.ID, name, inputIDsName, attentionMaskName, tokenTypeIDsName)
		}
	}

	outName := opts.OutputName
	if outName == "" {
		outName = "last_hidden_state"
	}

	session, err := ort.NewDynamicAdvancedSession(modelPath, inNames, []string{outName}, nil)
	if err != nil {
		return nil, fmt.Errorf("onnx: creating a session for model %q from %s: %w", model.ID, modelPath, err)
	}

	return &Embedder{
		model:   model,
		tok:     tok,
		inNames: inNames,
		outName: outName,
		session: session,
	}, nil
}

// initRuntime initializes onnxruntime's environment once per process.
/*
 * ErrRuntimeUnavailable reports that onnxruntime's shared library could not be
 * loaded: it is not installed, or not where this process looked.
 *
 * It is distinguished from every other failure because it means something
 * different. A model that will not verify, a vocabulary that will not parse or
 * a tensor the model did not ask for are all WRONG, and a caller should say
 * so. A missing shared library is ABSENT, which is a property of the machine
 * rather than of the embedder -- the same kind of absence as the CLI the
 * claudecode and gemini integration suites skip on. Callers that can carry on
 * without an embedder (a test, or a host whose embedding rung is optional)
 * match on this and degrade; everything else is still an error.
 */
var ErrRuntimeUnavailable = errors.New("onnx: the onnxruntime shared library could not be loaded")

/*
 * libraryCandidates are the conventional install locations for onnxruntime on
 * this platform, in the order they are tried.
 *
 * This list exists because onnxruntime_go's own default is the bare name
 * "onnxruntime.so" on every platform, which is a Linux filename. On macOS,
 * where Homebrew installs /opt/homebrew/lib/libonnxruntime.dylib, that default
 * can never match -- so a machine with the library correctly installed still
 * reported it as missing, and the advice "brew install onnxruntime" did
 * nothing because it was already done.
 *
 * Only paths that EXIST are offered to onnxruntime_go: probing the filesystem
 * is cheap and keeps the environment initialized exactly once, which matters
 * because it is process-wide and not meaningfully retryable.
 */
func libraryCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/opt/homebrew/lib/libonnxruntime.dylib", // Homebrew, Apple silicon
			"/usr/local/lib/libonnxruntime.dylib",    // Homebrew, Intel
		}
	case "windows":
		return []string{"onnxruntime.dll"}
	default:
		return []string{
			"/usr/lib/libonnxruntime.so",
			"/usr/local/lib/libonnxruntime.so",
			"/usr/lib/x86_64-linux-gnu/libonnxruntime.so",
			"/usr/lib/aarch64-linux-gnu/libonnxruntime.so",
		}
	}
}

// findLibrary returns the first candidate that exists, or "".
func findLibrary() string {
	for _, path := range libraryCandidates() {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

func initRuntime(libPath string) error {
	initEnv.Lock()
	defer initEnv.Unlock()
	if initEnv.done {
		return initEnv.err
	}

	// Explicit beats the environment beats convention. A caller that named a
	// library gets exactly that one, so a wrong path fails loudly instead of
	// silently loading a different build.
	if libPath == "" {
		libPath = os.Getenv("ONNXRUNTIME_LIB_PATH")
	}
	searched := "the platform's conventional locations"
	if libPath == "" {
		libPath = findLibrary()
		searched = fmt.Sprintf("%v", libraryCandidates())
	}
	if libPath != "" {
		ort.SetSharedLibraryPath(libPath)
		searched = libPath
	}

	if err := ort.InitializeEnvironment(); err != nil {
		// Named so the message says what to do about it. onnxruntime_go
		// reports a dlopen failure as a plain error, so there is nothing more
		// specific to match on than the fact that initialization failed --
		// which, at this point, is overwhelmingly the library not being found.
		initEnv.err = fmt.Errorf("%w: searched %s (set ONNXRUNTIME_LIB_PATH or Options.SharedLibraryPath to choose one): %w",
			ErrRuntimeUnavailable, searched, err)
	}
	initEnv.done = true
	return initEnv.err
}

// Embed returns one unit-length vector per text, in the same order. Each
// vector is the model's token outputs mean-pooled over the unmasked tokens.
func (e *Embedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("onnx: embedding %d texts: %w", len(texts), err)
	}
	if len(texts) == 0 {
		return nil, nil
	}
	out := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += maxSubBatch {
		end := start + maxSubBatch
		if end > len(texts) {
			end = len(texts)
		}
		part, err := e.embedBatch(ctx, texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

// maxSubBatch bounds the tensor size of one inference run.
const maxSubBatch = 32

func (e *Embedder) embedBatch(ctx context.Context, texts []string) ([][]float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("onnx: embedding %d texts: %w", len(texts), err)
	}
	batch := len(texts)
	encs := make([]encoded, batch)
	seqLen := 0
	for i, text := range texts {
		encs[i] = e.tok.encode(text)
		if n := len(encs[i].inputIDs); n > seqLen {
			seqLen = n
		}
	}

	ids := make([]int64, batch*seqLen)
	mask := make([]int64, batch*seqLen)
	types := make([]int64, batch*seqLen)
	for i, enc := range encs {
		copy(ids[i*seqLen:], enc.inputIDs)
		copy(mask[i*seqLen:], enc.attentionMask)
		copy(types[i*seqLen:], enc.tokenTypeIDs)
		for j := len(enc.inputIDs); j < seqLen; j++ {
			ids[i*seqLen+j] = e.tok.pad
		}
	}

	shape := ort.NewShape(int64(batch), int64(seqLen))
	idsT, err := ort.NewTensor(shape, ids)
	if err != nil {
		return nil, fmt.Errorf("onnx: building the input_ids tensor: %w", err)
	}
	defer func() { _ = idsT.Destroy() }()
	maskT, err := ort.NewTensor(shape, mask)
	if err != nil {
		return nil, fmt.Errorf("onnx: building the attention_mask tensor: %w", err)
	}
	defer func() { _ = maskT.Destroy() }()
	typesT, err := ort.NewTensor(shape, types)
	if err != nil {
		return nil, fmt.Errorf("onnx: building the token_type_ids tensor: %w", err)
	}
	defer func() { _ = typesT.Destroy() }()

	dims := e.model.Dimensions
	outT, err := ort.NewEmptyTensor[float32](ort.NewShape(int64(batch), int64(seqLen), int64(dims)))
	if err != nil {
		return nil, fmt.Errorf("onnx: building the output tensor: %w", err)
	}
	defer func() { _ = outT.Destroy() }()

	// The model's own input order decides which tensor goes where: a model
	// that lists attention_mask first must not be fed input_ids there.
	inputs := make([]ort.Value, 0, len(e.inNames))
	for _, name := range e.inNames {
		switch name {
		case inputIDsName:
			inputs = append(inputs, idsT)
		case attentionMaskName:
			inputs = append(inputs, maskT)
		case tokenTypeIDsName:
			inputs = append(inputs, typesT)
		default:
			return nil, fmt.Errorf("onnx: model %q asks for input %q, which this package cannot fill", e.model.ID, name)
		}
	}

	e.mu.Lock()
	if e.session == nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("onnx: embedder for model %q is closed", e.model.ID)
	}
	err = e.session.Run(inputs, []ort.Value{outT})
	e.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("onnx: running inference for model %q on %d texts: %w", e.model.ID, batch, err)
	}

	hidden := outT.GetData()
	if len(hidden) != batch*seqLen*dims {
		return nil, fmt.Errorf("onnx: model %q returned %d values, want %d (%d texts x %d tokens x %d dimensions)", e.model.ID, len(hidden), batch*seqLen*dims, batch, seqLen, dims)
	}

	out := make([][]float32, batch)
	for i := range encs {
		vec := make([]float32, dims)
		var used float64
		for j := 0; j < seqLen; j++ {
			if mask[i*seqLen+j] == 0 {
				continue
			}
			used++
			base := (i*seqLen + j) * dims
			for d := 0; d < dims; d++ {
				vec[d] += hidden[base+d]
			}
		}
		if used > 0 {
			for d := range vec {
				vec[d] /= float32(used)
			}
		}
		out[i] = unit(vec)
	}
	return out, nil
}

// ModelID reports the model this embedder runs, so a caller recording which
// model built an index records the model rather than a Go type name.
func (e *Embedder) ModelID() string { return e.model.ID }

// Close releases the onnxruntime session. It is safe to call more than once.
func (e *Embedder) Close() error {
	var err error
	e.closeOnce.Do(func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.session != nil {
			if derr := e.session.Destroy(); derr != nil {
				err = fmt.Errorf("onnx: destroying the session for model %q: %w", e.model.ID, derr)
			}
			e.session = nil
		}
	})
	return err
}

// unit scales a vector to length 1, leaving an all-zero vector alone.
func unit(vec []float32) []float32 {
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	if sum == 0 {
		return vec
	}
	norm := float32(math.Sqrt(sum))
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}
