package server

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
	conversationevents "github.com/johnewart/pyxis/internal/assistant/conversationevents"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/llm/providers"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/policyhook"
	"github.com/johnewart/pyxis/toolregistry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

const resultTestSchema = `{"type":"object","properties":{"answer":{"type":"string"},"n":{"type":"integer"}},"required":["answer","n"]}`

// resultScriptBackend replies per round from script and records what each
// round was offered and sent.
type resultScriptBackend struct {
	stubBackend
	mu     sync.Mutex
	script func(round int) *llmv1.AssistantReply
	tools  [][]string
	msgs   [][]*llmv1.Message
}

func (b *resultScriptBackend) ChatStream(_ context.Context, msgs []*llmv1.Message, _ *llmv1.CallOptions, tools toolsurface.ToolSet, emit func(*llmv1.ConversationStreamFrame) error) error {
	var names []string
	for _, d := range tools.ProviderDefinitions() {
		names = append(names, d.GetName())
	}
	b.mu.Lock()
	b.tools = append(b.tools, names)
	b.msgs = append(b.msgs, msgs)
	n := len(b.tools)
	b.mu.Unlock()

	const turnID = "turn_result_spec"
	for _, f := range []*llmv1.ConversationStreamFrame{
		{SchemaVersion: conversationevents.SchemaVersion, Frame: &llmv1.ConversationStreamFrame_AssistantTurnStarted{AssistantTurnStarted: &llmv1.EvAssistantTurnStarted{TurnId: turnID}}},
		{SchemaVersion: conversationevents.SchemaVersion, Frame: &llmv1.ConversationStreamFrame_AssistantTurnFinished{AssistantTurnFinished: &llmv1.EvAssistantTurnFinished{TurnId: turnID}}},
		{SchemaVersion: conversationevents.SchemaVersion, Frame: &llmv1.ConversationStreamFrame_StreamComplete{StreamComplete: b.script(n)}},
	} {
		if err := emit(f); err != nil {
			return err
		}
	}
	return nil
}

func submitCall(id, args string) *llmv1.ToolCall {
	return &llmv1.ToolCall{Id: id, Name: "submit_result", ArgumentsJson: args}
}

// runResultTurn runs one ChatStream with a ResultSpec over bufconn and returns
// every frame received.
func runResultTurn(t *testing.T, be *resultScriptBackend, maxCorrections int32) []*llmv1.ConversationStreamFrame {
	t.Helper()
	return runResultTurnSchema(t, be, maxCorrections, resultTestSchema)
}

func runResultTurnSchema(t *testing.T, be *resultScriptBackend, maxCorrections int32, schema string) []*llmv1.ConversationStreamFrame {
	t.Helper()
	frames, err := runResultTurnHooks(t, be, maxCorrections, schema, nil)
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	return frames
}

// runResultTurnHooks runs the turn with policy hooks and returns the frames
// received plus the stream's terminal error, if any.
func runResultTurnHooks(t *testing.T, be *resultScriptBackend, maxCorrections int32, schema string, hooks policyhook.Hooks) ([]*llmv1.ConversationStreamFrame, error) {
	t.Helper()
	ctx := testScope.OutgoingContext(context.Background())
	reg, err := providers.NewRegistryFromEntries("stub_result", map[string]*providers.Entry{
		"stub_result": {ID: "stub_result", Kind: providerkind.OpenAI, Backend: be, DefaultModel: "gpt-4o-mini"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, db := sessionManagerWithSQLite(t, session.HubOptions{KeepEventLog: true})
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: "result_spec", LlmProviderId: strPtr("stub_result")}, testScope); err != nil {
		t.Fatal(err)
	}
	entries := map[string]map[string]string{testScope.TenantID: {"src/a.go": "package a\n"}}
	tools := toolregistry.New()
	handlers := toolexec.NewHandlers()
	if _, err := InstallBuiltinTools(tools, handlers, registerFakeFetchTool(entries)); err != nil {
		t.Fatal(err)
	}
	llmSrv := &LlmServer{
		Providers:       providers.NewComposite(reg, nil),
		Tools:           tools,
		Handlers:        handlers,
		SessionRuntimes: mgr,
		TurnRegister:    store.NewTurnRegister(db),
		PolicyHooks:     hooks,
	}
	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer()
	llmv1.RegisterLlmServiceServer(srv, llmSrv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	conn, err := grpc.DialContext(ctx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	stream, err := llmv1.NewLlmServiceClient(conn).ChatStream(ctx, &llmv1.ChatStreamRequest{
		Messages:   []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
		SessionId:  strPtr("result_spec"),
		ResultSpec: &llmv1.ResultSpec{JsonSchema: schema, Name: "Answer", MaxCorrections: maxCorrections},
	})
	if err != nil {
		t.Fatal(err)
	}
	var frames []*llmv1.ConversationStreamFrame
	for {
		f, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return frames, err
		}
		frames = append(frames, f)
	}
	return frames, nil
}

func TestChatStreamPolicySuppressesSubmitResult(t *testing.T) {
	be := &resultScriptBackend{script: func(int) *llmv1.AssistantReply { return &llmv1.AssistantReply{} }}
	hooks := policyhook.Funcs{FilterToolsFn: func(_ context.Context, r policyhook.FilterToolsRequest) (policyhook.FilterResult, error) {
		var keep []string
		for _, d := range r.Tools {
			if d.GetName() != "submit_result" {
				keep = append(keep, d.GetName())
			}
		}
		return policyhook.FilterResult{Decision: policyhook.DecisionAllow, AllowedToolNames: keep}, nil
	}}
	frames, err := runResultTurnHooks(t, be, 1, resultTestSchema, hooks)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("err = %v, want FailedPrecondition", err)
	}
	be.mu.Lock()
	calls := len(be.tools)
	be.mu.Unlock()
	if calls != 0 {
		t.Fatalf("provider called %d times, want 0", calls)
	}
	found := false
	for _, f := range frames {
		if tf := f.GetAssistantTurnFailed(); tf != nil {
			found = true
			if !strings.Contains(tf.GetError(), "submit_result") || !strings.Contains(tf.GetError(), "policy") {
				t.Fatalf("failure text = %q", tf.GetError())
			}
		}
	}
	if !found {
		t.Fatal("no AssistantTurnFailed frame")
	}
}

func lastTurnResult(t *testing.T, frames []*llmv1.ConversationStreamFrame) *llmv1.TurnResult {
	t.Helper()
	if len(frames) == 0 {
		t.Fatal("no frames")
	}
	tr := frames[len(frames)-1].GetTurnResult()
	if tr == nil {
		t.Fatalf("final frame is not a TurnResult: %v", frames[len(frames)-1])
	}
	for _, f := range frames[:len(frames)-1] {
		if f.GetTurnResult() != nil {
			t.Fatal("more than one TurnResult frame")
		}
	}
	return tr
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

const reviewFindingsSchema = `{"type":"object","properties":{"findings":{"type":"array","items":{"type":"object","properties":{"file":{"type":"string"},"severity":{"type":"string"},"message":{"type":"string"}},"required":["file","message"]}}},"required":["findings"]}`

func countNudges(be *resultScriptBackend) int {
	n := 0
	for _, round := range be.msgs {
		for _, m := range round {
			if m.GetRole() == "user" && m.GetContent() == toolsurface.ResultNudgeMessage {
				n++
			}
		}
	}
	// Each later round repeats earlier messages; count distinct by the last round.
	if len(be.msgs) > 0 {
		n = 0
		for _, m := range be.msgs[len(be.msgs)-1] {
			if m.GetRole() == "user" && m.GetContent() == toolsurface.ResultNudgeMessage {
				n++
			}
		}
	}
	return n
}

func TestResultSpec_RecoversResultFromText(t *testing.T) {
	const plain = `{"findings":[{"file":"a.go","severity":"high","message":"nil deref"}]}`
	for name, content := range map[string]string{
		"plain findings object": plain,
		"fenced json block":     "Here is my review:\n```json\n" + plain + "\n```\n",
	} {
		t.Run(name, func(t *testing.T) {
			be := &resultScriptBackend{script: func(int) *llmv1.AssistantReply {
				return &llmv1.AssistantReply{Id: "a", Content: content, FinishReason: "end_turn"}
			}}
			tr := lastTurnResult(t, runResultTurnSchema(t, be, 0, reviewFindingsSchema))
			if tr.GetJson() != plain || !tr.GetRecoveredFromText() {
				t.Fatalf("TurnResult = %v, want recovered json %s", tr, plain)
			}
			if len(be.tools) != 1 {
				t.Fatalf("rounds = %d, want 1 (no nudge)", len(be.tools))
			}
		})
	}
}

func TestResultSpec_NudgesOnceBeforeFailing(t *testing.T) {
	const good = `{"answer":"yes","n":2}`
	t.Run("submit after nudge succeeds", func(t *testing.T) {
		be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
			if round == 1 {
				return &llmv1.AssistantReply{Id: "a1", Content: "done {not json", FinishReason: "end_turn"}
			}
			return &llmv1.AssistantReply{Id: "a2", ToolCalls: []*llmv1.ToolCall{submitCall("c2", good)}}
		}}
		tr := lastTurnResult(t, runResultTurn(t, be, 0))
		if tr.GetJson() != good || tr.GetRecoveredFromText() {
			t.Fatalf("TurnResult = %v, want submitted json, not recovered", tr)
		}
		if len(be.tools) != 2 || countNudges(be) != 1 {
			t.Fatalf("rounds=%d nudges=%d, want 2 and 1", len(be.tools), countNudges(be))
		}
		if !strings.Contains(toolsurface.ResultNudgeMessage, "submit_result") {
			t.Fatal("nudge must name submit_result")
		}
	})
	t.Run("nothing after nudge is NOT_SUBMITTED", func(t *testing.T) {
		be := &resultScriptBackend{script: func(int) *llmv1.AssistantReply {
			return &llmv1.AssistantReply{Id: "a", Content: "just prose", FinishReason: "end_turn"}
		}}
		tr := lastTurnResult(t, runResultTurn(t, be, 0))
		if tr.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_NOT_SUBMITTED {
			t.Fatalf("got %v, want NOT_SUBMITTED", tr)
		}
		if len(be.tools) != 2 || countNudges(be) != 1 {
			t.Fatalf("rounds=%d nudges=%d, want 2 and 1", len(be.tools), countNudges(be))
		}
	})
}

func TestResultSpec_NotSubmittedReasonNamesText(t *testing.T) {
	be := &resultScriptBackend{script: func(int) *llmv1.AssistantReply {
		return &llmv1.AssistantReply{Id: "a", Content: `{"answer":1}`, FinishReason: "end_turn"}
	}}
	tr := lastTurnResult(t, runResultTurn(t, be, 0))
	errs := tr.GetLastErrors().GetErrors()
	if tr.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_NOT_SUBMITTED || len(errs) < 2 {
		t.Fatalf("got %v, want NOT_SUBMITTED with errors", tr)
	}
	if !strings.Contains(errs[0], "final message was not valid JSON for the schema") || len(errs) > 4 {
		t.Fatalf("last_errors = %v", errs)
	}
}

func TestChatStream_ResultSpec_ValidSubmissionEndsTurn(t *testing.T) {
	const good = `{"answer":"yes","n":2}`
	be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
		if round == 1 {
			return &llmv1.AssistantReply{Id: "a1", ToolCalls: []*llmv1.ToolCall{{Id: "c1", Name: "host_fetch", ArgumentsJson: `{"key":"src/a.go"}`}}}
		}
		return &llmv1.AssistantReply{Id: "a2", ToolCalls: []*llmv1.ToolCall{submitCall("c2", good)}}
	}}
	frames := runResultTurn(t, be, 0)
	if !contains(be.tools[0], "host_fetch") || !contains(be.tools[0], "submit_result") {
		t.Fatalf("round 1 tools = %v, want host_fetch and submit_result", be.tools[0])
	}
	tr := lastTurnResult(t, frames)
	if tr.GetJson() != good {
		t.Fatalf("TurnResult = %v, want json %s", tr, good)
	}
	if tr.GetRecoveredFromText() {
		t.Fatalf("TurnResult = %v, want recovered_from_text false", tr)
	}
	if n := countNudges(be); n != 0 {
		t.Fatalf("nudges = %d, want 0", n)
	}
	if len(be.tools) != 2 {
		t.Fatalf("turn should end after the submission round; rounds=%d", len(be.tools))
	}
}

func TestChatStream_ResultSpec_InvalidThenCorrected(t *testing.T) {
	const good = `{"answer":"yes","n":2}`
	be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
		if round == 1 {
			return &llmv1.AssistantReply{Id: "a1", ToolCalls: []*llmv1.ToolCall{submitCall("c1", `{"answer":"yes","n":"two"}`)}}
		}
		return &llmv1.AssistantReply{Id: "a2", ToolCalls: []*llmv1.ToolCall{submitCall("c2", good)}}
	}}
	frames := runResultTurn(t, be, 0)
	tr := lastTurnResult(t, frames)
	if tr.GetJson() != good {
		t.Fatalf("TurnResult = %v, want corrected json", tr)
	}
	var toolResult string
	for _, m := range be.msgs[1] {
		if m.GetRole() == "tool" && m.GetToolCallId() == "c1" {
			toolResult = m.GetContent()
		}
	}
	if !strings.Contains(toolResult, "rejected") || !strings.Contains(toolResult, "/n") {
		t.Fatalf("round 2 must carry validation errors as the tool result, got %q", toolResult)
	}
}

func TestChatStream_ResultSpec_RejectsDisableTools(t *testing.T) {
	ctx := testScope.OutgoingContext(context.Background())
	be := &cancelSilentBackend{turnID: "turn_dt", started: make(chan struct{})}
	env := newCancelEnv(t, ctx, "sess_result_disable_tools", be, true)
	st, err := env.client.ChatStream(ctx, &llmv1.ChatStreamRequest{
		Messages:    []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
		SessionId:   strPtr(env.sessionID),
		ResultSpec:  &llmv1.ResultSpec{JsonSchema: resultTestSchema},
		TurnOptions: &llmv1.TurnOptions{DisableTools: true},
	})
	if err == nil {
		_, err = st.Recv()
	}
	if status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "result_spec cannot be combined with disable_tools") {
		t.Fatalf("err = %v, want InvalidArgument about result_spec and disable_tools", err)
	}
}

func TestChatStream_ResultSpec_FailureOutcomes(t *testing.T) {
	t.Run("max corrections exceeded is INVALID", func(t *testing.T) {
		be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
			return &llmv1.AssistantReply{Id: "a", ToolCalls: []*llmv1.ToolCall{submitCall("c"+string(rune('0'+round)), `{"answer":1}`)}}
		}}
		tr := lastTurnResult(t, runResultTurn(t, be, 1))
		if tr.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID {
			t.Fatalf("got %v, want INVALID", tr)
		}
		if len(tr.GetLastErrors().GetErrors()) == 0 {
			t.Fatal("INVALID must carry the last errors")
		}
		if len(be.tools) != 2 {
			t.Fatalf("max_corrections=1 allows 2 submissions; rounds=%d", len(be.tools))
		}
	})
	t.Run("no submission is NOT_SUBMITTED", func(t *testing.T) {
		be := &resultScriptBackend{script: func(int) *llmv1.AssistantReply {
			return &llmv1.AssistantReply{Id: "a", Content: "just prose", FinishReason: "end_turn"}
		}}
		tr := lastTurnResult(t, runResultTurn(t, be, 0))
		if tr.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_NOT_SUBMITTED {
			t.Fatalf("got %v, want NOT_SUBMITTED", tr)
		}
	})
	t.Run("cancel is CANCELED", func(t *testing.T) {
		ctx := testScope.OutgoingContext(context.Background())
		be := &cancelSilentBackend{turnID: "turn_c", started: make(chan struct{})}
		env := newCancelEnv(t, ctx, "sess_result_cancel", be, true)
		st, err := env.client.ChatStream(ctx, &llmv1.ChatStreamRequest{
			Messages:   []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
			SessionId:  strPtr(env.sessionID),
			ResultSpec: &llmv1.ResultSpec{JsonSchema: resultTestSchema},
		})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-be.started
			env.stop(t, ctx)
		}()
		var last *llmv1.ConversationStreamFrame
		for {
			f, err := st.Recv()
			if err != nil {
				break
			}
			last = f
		}
		if last == nil || last.GetTurnResult().GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_CANCELED {
			t.Fatalf("final frame = %v, want TurnResult CANCELED", last)
		}
	})
}
