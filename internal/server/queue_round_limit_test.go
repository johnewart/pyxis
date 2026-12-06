package server

import (
	"io"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// runLimited drives ChatStream with the request the drainer builds for a
// queued entry limited to n tool rounds.
func runLimited(t *testing.T, be *alwaysToolsBackend, n int) {
	t.Helper()
	fp := &fakeToolProvider{result: "ok"}
	client, ctx, _ := grpcDispatchHarnessWith(t, fp, be)
	req := &llmv1.ChatStreamRequest{
		Messages:  []*llmv1.Message{{Role: "user", Content: "go", Id: "u1"}},
		SessionId: strPtr("agent_dispatch"),
	}
	applyQueuedRoundLimit(req, n)
	st, err := client.ChatStream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, rerr := st.Recv(); rerr == io.EOF {
			break
		} else if rerr != nil {
			t.Fatalf("stream: %v", rerr)
		}
	}
}

func assertToolRoundsThenText(t *testing.T, be *alwaysToolsBackend, n int) {
	t.Helper()
	if len(be.rounds) != n+1 {
		t.Fatalf("want %d rounds, got %d", n+1, len(be.rounds))
	}
	for i, r := range be.rounds[:n] {
		if r.toolCount == 0 {
			t.Fatalf("round %d should offer tools", i)
		}
	}
	if be.rounds[n].toolCount != 0 {
		t.Fatalf("final round must be text-only, got %d tools", be.rounds[n].toolCount)
	}
}

func TestQueuedRoundLimit_defaultOneToolRoundThenText(t *testing.T) {
	be := &alwaysToolsBackend{}
	runLimited(t, be, 1)
	assertToolRoundsThenText(t, be, 1)
}

func TestQueuedRoundLimit_threeCapsToolRounds(t *testing.T) {
	be := &alwaysToolsBackend{}
	runLimited(t, be, 3)
	assertToolRoundsThenText(t, be, 3)
}
