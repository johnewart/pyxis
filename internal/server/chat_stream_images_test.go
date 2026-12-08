package server

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	conversationevents "github.com/johnewart/pyxis/internal/assistant/conversationevents"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/llm/providers"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/internal/toolprovider"
	"github.com/johnewart/pyxis/internal/toolsurface"
	"github.com/johnewart/pyxis/toolregistry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// imageCaptureBackend records the messages of every ChatStream round. Round 1
// requests the inline tool image_tool; round 2 finishes.
type imageCaptureBackend struct {
	stubBackend
	mu     sync.Mutex
	rounds [][]*llmv1.Message
}

func (b *imageCaptureBackend) ChatStream(_ context.Context, msgs []*llmv1.Message, _ *llmv1.CallOptions, _ toolsurface.ToolSet, emit func(*llmv1.ConversationStreamFrame) error) error {
	b.mu.Lock()
	b.rounds = append(b.rounds, append([]*llmv1.Message(nil), msgs...))
	n := len(b.rounds)
	b.mu.Unlock()
	const turnID = "turn_img"
	frame := func(f *llmv1.ConversationStreamFrame) error {
		f.SchemaVersion = conversationevents.SchemaVersion
		return emit(f)
	}
	if err := frame(&llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantTurnStarted{AssistantTurnStarted: &llmv1.EvAssistantTurnStarted{TurnId: turnID}}}); err != nil {
		return err
	}
	reply := &llmv1.AssistantReply{Id: "asst_done", Content: "final", FinishReason: "end_turn"}
	if n == 1 {
		reply = &llmv1.AssistantReply{Id: "asst_tool", ToolCalls: []*llmv1.ToolCall{{Id: "call_img", Name: "image_tool", ArgumentsJson: `{}`}}}
	}
	if err := frame(&llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_AssistantTurnFinished{AssistantTurnFinished: &llmv1.EvAssistantTurnFinished{TurnId: turnID}}}); err != nil {
		return err
	}
	return frame(&llmv1.ConversationStreamFrame{Frame: &llmv1.ConversationStreamFrame_StreamComplete{StreamComplete: reply}})
}

// TestChatStream_ImagesReachBackend proves both image paths through a real
// ChatStream: a user message's Images reach the backend's message slice, and an
// inline tool's Result.Images land on the role "tool" message of the next round.
func TestChatStream_ImagesReachBackend(t *testing.T) {
	userImg := &llmv1.ImagePart{MimeType: "image/png", Data: []byte("user-png-bytes")}
	toolImg := &llmv1.ImagePart{MimeType: "image/jpeg", Data: []byte("tool-jpeg-bytes")}

	be := &imageCaptureBackend{}
	ctx := testScope.OutgoingContext(context.Background())
	reg, err := providers.NewRegistryFromEntries("stub_img", map[string]*providers.Entry{
		"stub_img": {ID: "stub_img", Kind: providerkind.OpenAI, Backend: be, DefaultModel: "gpt-4o-mini"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, db := sessionManagerWithSQLite(t, session.HubOptions{KeepEventLog: true})
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: "agent_img", LlmProviderId: strPtr("stub_img")}, testScope); err != nil {
		t.Fatal(err)
	}

	tools := toolregistry.New()
	handlers := toolexec.NewHandlers()
	if _, err := InstallBuiltinTools(tools, handlers, registerInlineBuiltin("image_tool", func(context.Context, json.RawMessage, toolexec.Invocation) (toolexec.Result, error) {
		return toolexec.Result{Content: "here is the image", Images: []*llmv1.ImagePart{toolImg}}, nil
	})); err != nil {
		t.Fatal(err)
	}

	llmSrv := &LlmServer{
		Providers:       providers.NewComposite(reg, nil),
		Tools:           tools,
		Handlers:        handlers,
		SessionRuntimes: mgr,
		ToolProviderHub: toolprovider.NewHub(),
		TurnRegister:    store.NewTurnRegister(db),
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
		Messages:  []*llmv1.Message{{Role: "user", Id: "u1", Content: "what is this?", Images: []*llmv1.ImagePart{userImg}}},
		SessionId: strPtr("agent_img"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := st.Recv(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}

	be.mu.Lock()
	defer be.mu.Unlock()
	if len(be.rounds) < 2 {
		t.Fatalf("expected 2 backend rounds, got %d", len(be.rounds))
	}
	var gotUser *llmv1.Message
	for _, m := range be.rounds[0] {
		if m.GetRole() == "user" {
			gotUser = m
		}
	}
	if gotUser == nil || len(gotUser.GetImages()) != 1 || string(gotUser.GetImages()[0].GetData()) != "user-png-bytes" || gotUser.GetImages()[0].GetMimeType() != "image/png" {
		t.Fatalf("user image did not reach the backend: %+v", gotUser)
	}
	var gotTool *llmv1.Message
	for _, m := range be.rounds[1] {
		if m.GetRole() == "tool" && m.GetToolCallId() == "call_img" {
			gotTool = m
		}
	}
	if gotTool == nil || len(gotTool.GetImages()) != 1 || string(gotTool.GetImages()[0].GetData()) != "tool-jpeg-bytes" {
		t.Fatalf("tool result image did not reach the backend's tool message: %+v", gotTool)
	}
}
