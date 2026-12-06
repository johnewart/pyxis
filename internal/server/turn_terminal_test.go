package server

import (
	"strings"
	"sync"
	"context"
	"encoding/json"
	"io"
	"net"
	"sync/atomic"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/llm/providers"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/toolregistry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// An ALWAYS terminal call (ask_user) in a round with a file edit: the card
// tool runs, the edit is not executed, and no further round starts.
func TestChatStream_AskUserWithEditInRound(t *testing.T) {
	const ws = "ws-terminal-edit"
	ctx := serverutil.Scope{TenantID: ws}.OutgoingContext(context.Background())

	be := &toolsThenTextBackend{round1Calls: []*llmv1.ToolCall{
		{Id: "call_ask", Name: "terminal_ask", ArgumentsJson: `{}`},
		{Id: "call_edit", Name: "edit_file", ArgumentsJson: `{}`},
	}}
	reg, err := providers.NewRegistryFromEntries("stub_term", map[string]*providers.Entry{
		"stub_term": {ID: "stub_term", Kind: providerkind.OpenAI, Backend: be, DefaultModel: "gpt-4o-mini"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := sessionManagerWithSQLite(t, session.HubOptions{KeepEventLog: true})
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{
		SessionId:     "agent_terminal_edit",
		LlmProviderId: strPtr("stub_term"),
	}, serverutil.Scope{TenantID: ws}); err != nil {
		t.Fatal(err)
	}
	llmSrv := &LlmServer{
		Providers:       providers.NewComposite(reg, nil),
		Tools:           toolregistry.New(),
		SessionRuntimes: mgr,
	}
	var askRan, editRan atomic.Bool
	for _, r := range []func(*toolregistry.Registry, *toolexec.Handlers) error{
		registerTerminalInlineBuiltin("terminal_ask", llmv1.TerminalKind_TERMINAL_KIND_ALWAYS, func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
			askRan.Store(true)
			return toolexec.Result{Content: `{"card":true}`, EndsTurn: true}, nil
		}),
		registerInlineBuiltin("edit_file", func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
			editRan.Store(true)
			return toolexec.Result{Content: "edited"}, nil
		}),
	} {
		if err := r(llmSrv.Tools, llmSrv.handlerSet()); err != nil {
			t.Fatal(err)
		}
	}

	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer()
	llmv1.RegisterLlmServiceServer(srv, llmSrv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop() })
	conn, err := grpc.DialContext(ctx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	st, err := llmv1.NewLlmServiceClient(conn).ChatStream(ctx, &llmv1.ChatStreamRequest{
		Messages:  []*llmv1.Message{{Role: "user", Content: "ask then edit", Id: "u1"}},
		SessionId: strPtr("agent_terminal_edit"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, err := st.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if !askRan.Load() {
		t.Fatal("terminal ask tool did not run")
	}
	if editRan.Load() {
		t.Fatal("edit ran in a round with an ALWAYS terminal call")
	}
	if be.rounds != 1 {
		t.Fatalf("model queried %d times, want 1", be.rounds)
	}
}

// runToolsChat runs one ChatStream (no ResultSpec) against be with the given
// tool registrations and drains the stream.
func runToolsChat(t *testing.T, be *resultScriptBackend, regs ...func(*toolregistry.Registry, *toolexec.Handlers) error) {
	t.Helper()
	ctx := testScope.OutgoingContext(context.Background())
	reg, err := providers.NewRegistryFromEntries("stub_tt", map[string]*providers.Entry{
		"stub_tt": {ID: "stub_tt", Kind: providerkind.OpenAI, Backend: be, DefaultModel: "gpt-4o-mini"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, _ := sessionManagerWithSQLite(t, session.HubOptions{KeepEventLog: true})
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: "tt_sess", LlmProviderId: strPtr("stub_tt")}, testScope); err != nil {
		t.Fatal(err)
	}
	llmSrv := &LlmServer{Providers: providers.NewComposite(reg, nil), Tools: toolregistry.New(), SessionRuntimes: mgr}
	for _, r := range regs {
		if err := r(llmSrv.Tools, llmSrv.handlerSet()); err != nil {
			t.Fatal(err)
		}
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
	st, err := llmv1.NewLlmServiceClient(conn).ChatStream(ctx, &llmv1.ChatStreamRequest{
		Messages:  []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
		SessionId: strPtr("tt_sess"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := st.Recv(); err == io.EOF {
			return
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func textReply(int) *llmv1.AssistantReply {
	return &llmv1.AssistantReply{Id: "a", Content: "done", FinishReason: "end_turn"}
}

// Two different terminal tools in one round conflict: neither runs and the
// next round offers only those two tools.
func TestChatStream_TerminalConflictOffersOnlyThoseTools(t *testing.T) {
	var ran atomic.Int32
	h := func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
		ran.Add(1)
		return toolexec.Result{Content: "x", EndsTurn: true}, nil
	}
	be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
		if round == 1 {
			return &llmv1.AssistantReply{Id: "a1", ToolCalls: []*llmv1.ToolCall{
				{Id: "c1", Name: "term_ask", ArgumentsJson: `{}`},
				{Id: "c2", Name: "term_submit", ArgumentsJson: `{}`},
			}}
		}
		return textReply(round)
	}}
	runToolsChat(t, be,
		registerTerminalInlineBuiltin("term_ask", llmv1.TerminalKind_TERMINAL_KIND_ALWAYS, h),
		registerTerminalInlineBuiltin("term_submit", llmv1.TerminalKind_TERMINAL_KIND_ALWAYS, h),
		registerInlineBuiltin("other", h))
	if ran.Load() != 0 {
		t.Fatalf("%d terminal calls ran in a conflicting round", ran.Load())
	}
	if len(be.tools) != 2 {
		t.Fatalf("rounds = %d, want 2", len(be.tools))
	}
	if got := be.tools[1]; len(got) != 2 || !contains(got, "term_ask") || !contains(got, "term_submit") {
		t.Fatalf("repair round offers %v, want only term_ask and term_submit", got)
	}
	var picked bool
	for _, m := range be.msgs[1] {
		if m.GetRole() == "tool" && strings.Contains(m.GetContent(), "Pick one") {
			picked = true
		}
	}
	if !picked {
		t.Fatal("conflict calls did not get a pick-one result")
	}
}

// A possibly terminal webhook runs first; when its result ends the turn the
// read call is not executed, otherwise the read call runs after it.
func TestChatStream_PossiblyTerminalWebhookThenRead(t *testing.T) {
	for _, ends := range []bool{true, false} {
		var mu sync.Mutex
		var order []string
		rec := func(n string) { mu.Lock(); order = append(order, n); mu.Unlock() }
		be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
			if round == 1 {
				return &llmv1.AssistantReply{Id: "a1", ToolCalls: []*llmv1.ToolCall{
					{Id: "c1", Name: "read_it", ArgumentsJson: `{}`},
					{Id: "c2", Name: "hook", ArgumentsJson: `{}`},
				}}
			}
			return textReply(round)
		}}
		runToolsChat(t, be,
			registerTerminalInlineBuiltin("hook", llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY, func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
				rec("hook")
				return toolexec.Result{Content: "ok", EndsTurn: ends}, nil
			}),
			registerInlineBuiltin("read_it", func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
				rec("read_it")
				return toolexec.Result{Content: "data"}, nil
			}))
		want, rounds := []string{"hook"}, 1
		if !ends {
			want, rounds = []string{"hook", "read_it"}, 2
		}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("ends=%v: order = %v, want %v", ends, order, want)
		}
		if len(be.tools) != rounds {
			t.Fatalf("ends=%v: rounds = %d, want %d", ends, len(be.tools), rounds)
		}
	}
}

// submit_result accepted mid-round: the other calls are not executed, a
// second submit_result changes nothing, and no further round starts.
func TestChatStream_SubmitResultAcceptedMidRound(t *testing.T) {
	const first = `{"answer":"first","n":1}`
	be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
		return &llmv1.AssistantReply{Id: "a1", ToolCalls: []*llmv1.ToolCall{
			{Id: "c1", Name: "host_fetch", ArgumentsJson: `{"key":"src/a.go"}`},
			submitCall("c2", first),
			submitCall("c3", `{"answer":"second","n":2}`),
		}}
	}}
	tr := lastTurnResult(t, runResultTurn(t, be, 0))
	if tr.GetJson() != first {
		t.Fatalf("TurnResult = %v, want first submission %s", tr, first)
	}
	if len(be.tools) != 1 {
		t.Fatalf("rounds = %d, want 1", len(be.tools))
	}
}

// Repeated invalid submit_result ends the turn after the retry limit with the
// last validation errors: 3 repair rounds by default, 1 with an override of 1.
func TestChatStream_SubmitRetryLimitDefaultAndOverride(t *testing.T) {
	for _, tc := range []struct {
		override int32
		rounds   int
	}{{0, 4}, {1, 2}} {
		be := &resultScriptBackend{script: func(round int) *llmv1.AssistantReply {
			return &llmv1.AssistantReply{Id: "a", ToolCalls: []*llmv1.ToolCall{submitCall("c"+string(rune('0'+round)), `{"answer":1}`)}}
		}}
		tr := lastTurnResult(t, runResultTurn(t, be, tc.override))
		if tr.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID || len(tr.GetLastErrors().GetErrors()) == 0 {
			t.Fatalf("override %d: got %v, want INVALID with last errors", tc.override, tr)
		}
		if len(be.tools) != tc.rounds {
			t.Fatalf("override %d: rounds = %d, want %d", tc.override, len(be.tools), tc.rounds)
		}
		for r := 1; r < len(be.tools); r++ {
			if len(be.tools[r]) != 1 || be.tools[r][0] != "submit_result" {
				t.Fatalf("override %d: repair round %d offers %v, want only submit_result", tc.override, r, be.tools[r])
			}
		}
	}
}
