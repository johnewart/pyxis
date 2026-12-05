// Package runner drives llmd turns in-process.
//
// Everything here goes through the LLM interface rather than *server.LlmServer
// directly, so callers are testable against a fake without a provider, a
// database or a network.
package runner

import (
	"context"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// LLM is the slice of llmd's LlmService this package uses for turn traffic.
// It deliberately has no EnsureSession.
type LLM interface {
	ChatStream(req *llmv1.ChatStreamRequest, stream grpc.ServerStreamingServer[llmv1.ConversationStreamFrame]) error
	// CancelTurn stops the session's in-flight turn INSIDE llmd. A ChatStream
	// turn runs on a server-owned context: dropping the client stream does not
	// stop it, and the session stays busy until it ends on its own.
	CancelTurn(ctx context.Context, req *llmv1.CancelTurnRequest) (*llmv1.CancelTurnResponse, error)
	GetSessionHistory(ctx context.Context, req *llmv1.GetSessionHistoryRequest) (*llmv1.GetSessionHistoryResponse, error)
	GenerateOnce(ctx context.Context, req *llmv1.GenerateOnceRequest) (*llmv1.AssistantReply, error)
	DestroySession(ctx context.Context, req *llmv1.DestroySessionRequest) (*llmv1.DestroySessionResponse, error)
}

// frameSink receives each streamed frame. Returning an error aborts the
// stream, which is how a canceled run stops a turn mid-flight.
type frameSink func(f *llmv1.ConversationStreamFrame) error

// collector adapts a ChatStream call to an in-process consumer.
//
// llmd streams to a gRPC server stream; the caller is in the same process, so
// rather than dialing itself over loopback it implements the stream interface
// directly. Send is called on llmd's goroutine.
type collector struct {
	ctx  context.Context
	sink frameSink
}

func newCollector(ctx context.Context, sink frameSink) *collector {
	return &collector{ctx: ctx, sink: sink}
}

func (c *collector) Send(f *llmv1.ConversationStreamFrame) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if c.sink == nil {
		return nil
	}
	return c.sink(f)
}

func (c *collector) Context() context.Context     { return c.ctx }
func (c *collector) SetHeader(metadata.MD) error  { return nil }
func (c *collector) SendHeader(metadata.MD) error { return nil }
func (c *collector) SetTrailer(metadata.MD)       {}
func (c *collector) SendMsg(any) error            { return nil }
func (c *collector) RecvMsg(any) error            { return nil }

// cancelTimeout bounds the detached CancelTurn call.
const cancelTimeout = 10 * time.Second

// RunTurn runs one ChatStream turn for req, with spec as its ResultSpec when
// non-nil, feeding every frame to obs (which may be nil). It returns the typed
// TurnResult the stream carried (nil when the turn had no result frame).
//
// If ctx is canceled, RunTurn calls CancelTurn for the session on a context
// detached from the cancellation, so the turn stops inside llmd, and returns
// the ctx error without waiting for the stream to finish.
func RunTurn(ctx context.Context, llm LLM, req *llmv1.ChatStreamRequest, spec *llmv1.ResultSpec, obs *TurnObserver) (*llmv1.TurnResult, error) {
	if obs == nil {
		obs = &TurnObserver{}
	}
	if spec != nil {
		req.ResultSpec = spec
	}
	var (
		mu     sync.Mutex
		result *llmv1.TurnResult
	)
	col := newCollector(ctx, func(f *llmv1.ConversationStreamFrame) error {
		obs.observe(f)
		if r := f.GetTurnResult(); r != nil {
			mu.Lock()
			result = r
			mu.Unlock()
		}
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- llm.ChatStream(req, col) }()

	select {
	case err := <-done:
		if cerr := ctx.Err(); cerr != nil {
			cancelInside(ctx, llm, req.GetSessionId())
			return nil, cerr
		}
		if err != nil {
			return nil, err
		}
	case <-ctx.Done():
		cancelInside(ctx, llm, req.GetSessionId())
		return nil, ctx.Err()
	}
	if msg := obs.Failure(); msg != "" {
		return nil, fmt.Errorf("turn failed: %s", msg)
	}
	mu.Lock()
	defer mu.Unlock()
	return result, nil
}

// cancelInside stops the session's turn inside llmd using a fresh context.
func cancelInside(ctx context.Context, llm LLM, sessionID string) {
	cctx, stop := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
	defer stop()
	if _, err := llm.CancelTurn(cctx, &llmv1.CancelTurnRequest{SessionId: sessionID}); err != nil {
		log.Printf("runner: CancelTurn for session %q: %v", sessionID, err)
	}
}

// TurnObserver accumulates what a turn produced and how alive it looks.
//
// The activity counter is what a watchdog compares across ticks, so it must
// advance on ANY sign of life (text, thinking, and tool-call boundaries), not
// on text alone. An agent that spends minutes inside a tool call streams no
// text while it is busiest, and counting only text would make a watchdog abort
// exactly those healthy turns.
type TurnObserver struct {
	text      textBuffer
	activity  atomic.Int64
	openTools atomic.Int64
	running   atomic.Bool
	failed    atomic.Pointer[string]
}

// textBuffer is a mutex-guarded accumulator; deltas arrive on llmd's goroutine
// while a watchdog reads from its own.
type textBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (s *textBuffer) append(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b = append(s.b, v...)
}

func (s *textBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return string(s.b)
}

// Text is the assistant text produced so far.
func (o *TurnObserver) Text() string { return o.text.String() }

// Activity is the monotonic liveness counter.
func (o *TurnObserver) Activity() int { return int(o.activity.Load()) }

// OpenToolCalls is the number of tool calls currently executing.
func (o *TurnObserver) OpenToolCalls() int { return int(o.openTools.Load()) }

// Running reports whether a turn is in flight.
func (o *TurnObserver) Running() bool { return o.running.Load() }

// Failure returns the turn's failure message, if it reported one.
func (o *TurnObserver) Failure() string {
	if p := o.failed.Load(); p != nil {
		return *p
	}
	return ""
}

// observe folds one frame into the observer.
func (o *TurnObserver) observe(f *llmv1.ConversationStreamFrame) {
	switch {
	case f.GetAssistantTurnStarted() != nil:
		o.running.Store(true)
		o.activity.Add(1)

	case f.GetAssistantTextDelta() != nil:
		o.text.append(f.GetAssistantTextDelta().GetDelta())
		o.activity.Add(1)

	case f.GetAssistantThinkingDelta() != nil:
		// Thinking is liveness but not answer text.
		o.activity.Add(1)

	case f.GetToolExecutionStarted() != nil:
		o.openTools.Add(1)
		o.activity.Add(1)

	case f.GetToolExecutionFinished() != nil:
		if o.openTools.Load() > 0 {
			o.openTools.Add(-1)
		}
		o.activity.Add(1)

	case f.GetToolCallStreamStarted() != nil, f.GetToolCallStreamFinished() != nil:
		o.activity.Add(1)

	case f.GetAssistantTurnFailed() != nil:
		msg := f.GetAssistantTurnFailed().GetError()
		o.failed.Store(&msg)
		o.running.Store(false)

	case f.GetConversationAborted() != nil:
		msg := "conversation aborted"
		o.failed.Store(&msg)
		o.running.Store(false)

	case f.GetStreamComplete() != nil, f.GetAssistantTurnFinished() != nil:
		o.running.Store(false)
	}
}
