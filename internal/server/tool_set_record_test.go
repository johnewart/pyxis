package server

import (
	"context"
	"errors"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"testing"

	conversationevents "github.com/johnewart/pyxis/internal/assistant/conversationevents"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/assistant/session"
	"github.com/johnewart/pyxis/internal/llm/providerkind"
	"github.com/johnewart/pyxis/internal/llm/providers"
	"github.com/johnewart/pyxis/internal/metrics"
	"github.com/johnewart/pyxis/internal/serverutil"
	"github.com/johnewart/pyxis/internal/store"
	"github.com/johnewart/pyxis/internal/toolexec"
	"github.com/johnewart/pyxis/internal/toolsurface"
	"github.com/johnewart/pyxis/llmdlog"
	"github.com/johnewart/pyxis/toolregistry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// fakeToolRecords is an in-memory ToolRecordWriter. A set's "hash" is its
// sorted, comma-joined tool names.
type fakeToolRecords struct {
	mu      sync.Mutex
	failErr error
	records map[int64][2]string
	puts    int
}

func (f *fakeToolRecords) PutToolSet(_ context.Context, _ serverutil.Scope, defs []*llmv1.ToolDefinition) (string, error) {
	if f.failErr != nil {
		return "", f.failErr
	}
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.GetName())
	}
	sort.Strings(names)
	return strings.Join(names, ","), nil
}

func (f *fakeToolRecords) PutCallRecord(_ context.Context, _ serverutil.Scope, _ string, turnSeq int64, reg, off string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.puts++
	if f.records == nil {
		f.records = map[int64][2]string{}
	}
	f.records[turnSeq] = [2]string{reg, off}
	return nil
}

func (f *fakeToolRecords) sets(t *testing.T) (seqs []int64, byseq map[int64][2]string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	byseq = map[int64][2]string{}
	for k, v := range f.records {
		seqs = append(seqs, k)
		byseq[k] = v
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	return seqs, byseq
}

// twoCallBackend makes two model calls: call 1 asks for host_fetch (and
// registers lateTool while running), call 2 answers.
type twoCallBackend struct {
	stubBackend
	mu       sync.Mutex
	n        int
	onCall1  func()
}

func (b *twoCallBackend) ChatStream(_ context.Context, _ []*llmv1.Message, _ *llmv1.CallOptions, _ toolsurface.ToolSet, emit func(*llmv1.ConversationStreamFrame) error) error {
	b.mu.Lock()
	b.n++
	n := b.n
	b.mu.Unlock()
	if n == 1 && b.onCall1 != nil {
		b.onCall1()
	}
	const turnID = "turn_set_record"
	if err := emit(&llmv1.ConversationStreamFrame{
		SchemaVersion: conversationevents.SchemaVersion,
		Frame:         &llmv1.ConversationStreamFrame_AssistantTurnStarted{AssistantTurnStarted: &llmv1.EvAssistantTurnStarted{TurnId: turnID}},
	}); err != nil {
		return err
	}
	reply := &llmv1.AssistantReply{Id: "asst_final", Content: "done", FinishReason: "end_turn"}
	if n == 1 {
		reply = &llmv1.AssistantReply{Id: "asst_fetch", ToolCalls: []*llmv1.ToolCall{
			{Id: "call_fetch", Name: "host_fetch", ArgumentsJson: `{"key":"src/a.go"}`},
		}}
	}
	if err := emit(&llmv1.ConversationStreamFrame{
		SchemaVersion: conversationevents.SchemaVersion,
		Frame:         &llmv1.ConversationStreamFrame_AssistantTurnFinished{AssistantTurnFinished: &llmv1.EvAssistantTurnFinished{TurnId: turnID}},
	}); err != nil {
		return err
	}
	return emit(&llmv1.ConversationStreamFrame{
		SchemaVersion: conversationevents.SchemaVersion,
		Frame:         &llmv1.ConversationStreamFrame_StreamComplete{StreamComplete: reply},
	})
}

const lateToolName = "late_tool"

// runToolSetChat runs a two-call ChatStream with repo recording into m's
// registry. disabled names are hidden for the session; lateReg registers
// late_tool while call 1 runs.
func runToolSetChat(t *testing.T, repo ToolRecordWriter, m *metrics.Metrics, disabled []string, lateReg bool) {
	t.Helper()
	ctx := testScope.OutgoingContext(context.Background())
	be := &twoCallBackend{}
	reg, err := providers.NewRegistryFromEntries("stub_rec", map[string]*providers.Entry{
		"stub_rec": {ID: "stub_rec", Kind: providerkind.OpenAI, Backend: be, DefaultModel: "gpt-4o-mini"},
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, db := sessionManagerWithSQLite(t, session.HubOptions{KeepEventLog: true})
	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{
		SessionId: "set_rec", LlmProviderId: strPtr("stub_rec"), DisabledTools: disabled,
	}, testScope); err != nil {
		t.Fatal(err)
	}
	tools := toolregistry.New()
	handlers := toolexec.NewHandlers()
	if _, err := InstallBuiltinTools(tools, handlers,
		registerFakeRelatedTool(map[string]map[string][]string{testScope.TenantID: {"src/a.go": {"src/b.go"}}}),
		registerFakeFetchTool(map[string]map[string]string{testScope.TenantID: {"src/a.go": "package a\n"}})); err != nil {
		t.Fatal(err)
	}
	if err := tools.Register(probeToolDefinition()); err != nil {
		t.Fatal(err)
	}
	if lateReg {
		be.onCall1 = func() {
			if err := tools.Register(&llmv1.ToolDefinition{Name: lateToolName, Description: "late", ParametersSchemaJson: `{"type":"object","properties":{}}`}); err != nil {
				t.Errorf("register late tool: %v", err)
			}
		}
	}
	srvImpl := &LlmServer{
		Providers: providers.NewComposite(reg, nil), Tools: tools, Handlers: handlers,
		SessionRuntimes: mgr, TurnRegister: store.NewTurnRegister(db),
		ToolRecords: repo, ToolRecordMetrics: metrics.NewToolRecords(m),
	}
	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer()
	llmv1.RegisterLlmServiceServer(srv, srvImpl)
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
		Messages:  []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
		SessionId: strPtr("set_rec"),
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		_, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ChatStream: %v", err)
		}
	}
	if be.n != 2 {
		t.Fatalf("model calls = %d, want 2", be.n)
	}
}

func counterValue(t *testing.T, m *metrics.Metrics, name string) float64 {
	t.Helper()
	fams, err := m.Gatherer().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fams {
		if f.GetName() == name {
			return f.GetMetric()[0].GetCounter().GetValue()
		}
	}
	t.Fatalf("metric %s not found", name)
	return 0
}

func hasName(set, name string) bool {
	for _, n := range strings.Split(set, ",") {
		if n == name {
			return true
		}
	}
	return false
}

func TestChatStream_RecordsToolSetPerCall(t *testing.T) {
	repo := &fakeToolRecords{}
	runToolSetChat(t, repo, metrics.New(), nil, true)
	seqs, by := repo.sets(t)
	if len(seqs) != 2 || seqs[0] == seqs[1] {
		t.Fatalf("records seqs = %v, want two distinct", seqs)
	}
	// A tool registered while call 1 runs is absent from call 1's record
	// and present in call 2's.
	if hasName(by[seqs[0]][0], lateToolName) || hasName(by[seqs[0]][1], lateToolName) {
		t.Fatalf("call 1 record contains %s: %v", lateToolName, by[seqs[0]])
	}
	if !hasName(by[seqs[1]][0], lateToolName) || !hasName(by[seqs[1]][1], lateToolName) {
		t.Fatalf("call 2 record lacks %s: %v", lateToolName, by[seqs[1]])
	}
}

func TestChatStream_RecordsDisabledToolAsRegisteredOnly(t *testing.T) {
	repo := &fakeToolRecords{}
	runToolSetChat(t, repo, metrics.New(), []string{disabledToolsProbeName}, false)
	seqs, by := repo.sets(t)
	if len(seqs) == 0 {
		t.Fatal("no records")
	}
	for _, s := range seqs {
		if !hasName(by[s][0], disabledToolsProbeName) {
			t.Fatalf("seq %d: disabled tool missing from registered: %q", s, by[s][0])
		}
		if hasName(by[s][1], disabledToolsProbeName) {
			t.Fatalf("seq %d: disabled tool in offered: %q", s, by[s][1])
		}
	}
}

func TestChatStream_ToolSetRecordWrittenCounter(t *testing.T) {
	m := metrics.New()
	repo := &fakeToolRecords{}
	runToolSetChat(t, repo, m, nil, false)
	if got := counterValue(t, m, "llmd_tool_record_written_total"); got != 2 {
		t.Fatalf("written = %v, want 2 (one per successful write)", got)
	}
	if got := counterValue(t, m, "llmd_tool_record_failed_total"); got != 0 {
		t.Fatalf("failed = %v, want 0", got)
	}
}

func TestChatStream_ToolSetRecordFailureCounted(t *testing.T) {
	var buf strings.Builder
	var bufMu sync.Mutex
	llmdlog.SetSink(func(r llmdlog.Record) {
		bufMu.Lock()
		defer bufMu.Unlock()
		buf.WriteString(r.Message + "\n")
	})
	t.Cleanup(func() { llmdlog.SetSink(nil) })
	m := metrics.New()
	repo := &fakeToolRecords{failErr: errors.New("disk on fire")}
	runToolSetChat(t, repo, m, nil, false) // fails the test if the call errors
	if got := counterValue(t, m, "llmd_tool_record_failed_total"); got != 2 {
		t.Fatalf("failed = %v, want 2", got)
	}
	if got := counterValue(t, m, "llmd_tool_record_written_total"); got != 0 {
		t.Fatalf("written = %v, want 0", got)
	}
	if !strings.Contains(buf.String(), "disk on fire") || !strings.Contains(buf.String(), "turn_seq=") {
		t.Fatalf("error not logged with context: %q", buf.String())
	}
}
