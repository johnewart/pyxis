package runner

import (
	"context"
	"sync"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/grpc"
)

// The assertion that *server.LlmServer satisfies LLM lives in
// internal/server/pipeline_server_test.go: server imports pipeline, which
// imports this package, so this package's tests cannot import server.

// ── a fake llmd ─────────────────────────────────────────────────────────────

type fakeLLM struct {
	mu sync.Mutex

	streamed  []*llmv1.ChatStreamRequest
	oneShots  []*llmv1.GenerateOnceRequest
	cancelled []*llmv1.CancelTurnRequest

	// stream is the frame script for ChatStream; nil sends a clean turn.
	stream  func(req *llmv1.ChatStreamRequest, send func(*llmv1.ConversationStreamFrame) error) error
	oneShot func(req *llmv1.GenerateOnceRequest) (string, error)
	history []*llmv1.Message
}

var _ LLM = (*fakeLLM)(nil)

func (f *fakeLLM) ChatStream(req *llmv1.ChatStreamRequest, stream grpc.ServerStreamingServer[llmv1.ConversationStreamFrame]) error {
	f.mu.Lock()
	f.streamed = append(f.streamed, req)
	script := f.stream
	f.mu.Unlock()
	if script == nil {
		return stream.Send(streamComplete())
	}
	return script(req, stream.Send)
}

func (f *fakeLLM) GetSessionHistory(context.Context, *llmv1.GetSessionHistoryRequest) (*llmv1.GetSessionHistoryResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &llmv1.GetSessionHistoryResponse{Messages: f.history}, nil
}

func (f *fakeLLM) GenerateOnce(_ context.Context, req *llmv1.GenerateOnceRequest) (*llmv1.AssistantReply, error) {
	f.mu.Lock()
	f.oneShots = append(f.oneShots, req)
	answer := f.oneShot
	f.mu.Unlock()
	if answer == nil {
		return &llmv1.AssistantReply{}, nil
	}
	text, err := answer(req)
	if err != nil {
		return nil, err
	}
	return &llmv1.AssistantReply{Content: text}, nil
}

func (f *fakeLLM) DestroySession(context.Context, *llmv1.DestroySessionRequest) (*llmv1.DestroySessionResponse, error) {
	return &llmv1.DestroySessionResponse{}, nil
}

func (f *fakeLLM) CancelTurn(_ context.Context, req *llmv1.CancelTurnRequest) (*llmv1.CancelTurnResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, req)
	return &llmv1.CancelTurnResponse{}, nil
}

// frame helpers
func textDelta(s string) *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantTextDelta{
		AssistantTextDelta: &llmv1.EvAssistantTextDelta{Delta: s}}}
}

func thinkingDelta() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantThinkingDelta{
		AssistantThinkingDelta: &llmv1.EvAssistantThinkingDelta{}}}
}

func turnStarted() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantTurnStarted{
		AssistantTurnStarted: &llmv1.EvAssistantTurnStarted{}}}
}

func toolCallStreamStarted() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_ToolCallStreamStarted{
		ToolCallStreamStarted: &llmv1.EvToolCallStreamStarted{}}}
}

func toolCallStreamFinished() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_ToolCallStreamFinished{
		ToolCallStreamFinished: &llmv1.EvToolCallStreamFinished{}}}
}

func toolStarted(name string) *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_ToolExecutionStarted{
		ToolExecutionStarted: &llmv1.EvToolExecutionStarted{Name: name}}}
}

func toolFinished() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_ToolExecutionFinished{
		ToolExecutionFinished: &llmv1.EvToolExecutionFinished{}}}
}

func streamComplete() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_StreamComplete{
		StreamComplete: &llmv1.AssistantReply{}}}
}

func turnFailed(msg string) *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantTurnFailed{
		AssistantTurnFailed: &llmv1.EvAssistantTurnFailed{Error: msg}}}
}

func aborted() *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_ConversationAborted{
		ConversationAborted: &llmv1.EvConversationAborted{}}}
}

// runThrough streams the frames from the fake LLM through a collector into an
// observer, as a caller would.
func runThrough(t *testing.T, llm *fakeLLM, obs *TurnObserver) {
	t.Helper()
	col := newCollector(context.Background(), func(f *llmv1.ConversationStreamFrame) error {
		obs.observe(f)
		return nil
	})
	if err := llm.ChatStream(&llmv1.ChatStreamRequest{}, col); err != nil {
		t.Fatalf("chat stream: %v", err)
	}
}

func TestTurnObserver_StreamedFailureIsATurnFailure(t *testing.T) {
	llm := &fakeLLM{stream: func(_ *llmv1.ChatStreamRequest, send func(*llmv1.ConversationStreamFrame) error) error {
		_ = send(turnStarted())
		_ = send(turnFailed("provider refused"))
		// The stream itself ends cleanly.
		return send(streamComplete())
	}}
	obs := &TurnObserver{}
	runThrough(t, llm, obs)
	if obs.Failure() != "provider refused" {
		t.Fatalf("failure = %q", obs.Failure())
	}
	if obs.Running() {
		t.Fatal("a failed turn must not be running")
	}
}

func TestTurnObserver_AbortedSetsFailureAndClearsRunning(t *testing.T) {
	obs := &TurnObserver{}
	obs.observe(turnStarted())
	if !obs.Running() {
		t.Fatal("expected running after turn started")
	}
	obs.observe(aborted())
	if obs.Failure() == "" || obs.Running() {
		t.Fatalf("failure=%q running=%v", obs.Failure(), obs.Running())
	}
}

func TestTurnObserver_ActivityAdvancesOnThinkingAndToolCalls(t *testing.T) {
	frames := []*llmv1.ConversationStreamFrame{
		thinkingDelta(),
		toolCallStreamStarted(),
		toolCallStreamFinished(),
		toolStarted("x"),
		toolFinished(),
		textDelta("hi"),
	}
	llm := &fakeLLM{stream: func(_ *llmv1.ChatStreamRequest, send func(*llmv1.ConversationStreamFrame) error) error {
		for _, f := range frames {
			if err := send(f); err != nil {
				return err
			}
		}
		return nil
	}}
	obs := &TurnObserver{}
	for i, f := range frames {
		before := obs.Activity()
		obs.observe(f)
		if obs.Activity() <= before {
			t.Fatalf("frame %d did not advance activity", i)
		}
	}
	if obs.Text() != "hi" {
		t.Fatalf("text = %q", obs.Text())
	}
	runThrough(t, llm, &TurnObserver{})
}

func TestTurnObserver_OpenToolCallsNeverNegative(t *testing.T) {
	obs := &TurnObserver{}
	obs.observe(toolFinished())
	if obs.OpenToolCalls() != 0 {
		t.Fatalf("open = %d, want 0", obs.OpenToolCalls())
	}
	obs.observe(toolStarted("a"))
	obs.observe(toolStarted("b"))
	if obs.OpenToolCalls() != 2 {
		t.Fatalf("open = %d, want 2", obs.OpenToolCalls())
	}
	obs.observe(toolFinished())
	obs.observe(toolFinished())
	obs.observe(toolFinished())
	if obs.OpenToolCalls() != 0 {
		t.Fatalf("open = %d, want 0", obs.OpenToolCalls())
	}
}

func resultFrame(js string) *llmv1.ConversationStreamFrame {
	return &llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_TurnResult{
		TurnResult: &llmv1.TurnResult{Outcome: &llmv1.TurnResult_Json{Json: js}}}}
}

func TestRunTurn_ReturnsTypedResultWhenResultSpecSet(t *testing.T) {
	llm := &fakeLLM{stream: func(_ *llmv1.ChatStreamRequest, send func(*llmv1.ConversationStreamFrame) error) error {
		_ = send(turnStarted())
		_ = send(resultFrame(`{"ok":true}`))
		return send(streamComplete())
	}}
	sid := "s1"
	spec := &llmv1.ResultSpec{Name: "r", JsonSchema: `{"type":"object"}`}
	res, err := RunTurn(context.Background(), llm, &llmv1.ChatStreamRequest{SessionId: &sid}, spec, nil)
	if err != nil {
		t.Fatalf("turn: %v", err)
	}
	if res.GetJson() != `{"ok":true}` {
		t.Fatalf("result = %v", res)
	}
	if llm.streamed[0].GetResultSpec() != spec {
		t.Fatal("ResultSpec was not set on the request")
	}
}

func TestRunTurn_CancelCallsCancelTurn(t *testing.T) {
	started := make(chan struct{})
	llm := &fakeLLM{stream: func(_ *llmv1.ChatStreamRequest, _ func(*llmv1.ConversationStreamFrame) error) error {
		close(started)
		select {} // never returns on its own
	}}
	ctx, cancel := context.WithCancel(context.Background())
	sid := "sess-9"
	errc := make(chan error, 1)
	go func() {
		_, err := RunTurn(ctx, llm, &llmv1.ChatStreamRequest{SessionId: &sid}, nil, nil)
		errc <- err
	}()
	<-started
	cancel()
	select {
	case err := <-errc:
		if err != context.Canceled {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turn did not return promptly")
	}
	llm.mu.Lock()
	defer llm.mu.Unlock()
	if len(llm.cancelled) != 1 || llm.cancelled[0].GetSessionId() != sid {
		t.Fatalf("cancelled = %v", llm.cancelled)
	}
}

func TestRunTurn_StreamedFailureIsAnError(t *testing.T) {
	llm := &fakeLLM{stream: func(_ *llmv1.ChatStreamRequest, send func(*llmv1.ConversationStreamFrame) error) error {
		_ = send(turnFailed("boom"))
		return send(streamComplete())
	}}
	obs := &TurnObserver{}
	if _, err := RunTurn(context.Background(), llm, &llmv1.ChatStreamRequest{}, nil, obs); err == nil {
		t.Fatal("expected error")
	}
	if obs.Failure() != "boom" {
		t.Fatalf("failure = %q", obs.Failure())
	}
}

func TestCollector_CanceledContextStopsSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	col := newCollector(ctx, nil)
	if err := col.Send(textDelta("a")); err != nil {
		t.Fatalf("send: %v", err)
	}
	cancel()
	if err := col.Send(textDelta("b")); err == nil {
		t.Fatal("send after cancel must fail")
	}
}
