package mcpserver

import (
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// testGate builds a gate whose tools declare ALWAYS for ask_user,
// submit_result and custom_end, and NEVER for everything else.
func testGate(hold bool, stop func()) *roundGate {
	g := newRoundGate(hold, stop)
	g.SetKindResolver(func(name string) llmv1.TerminalKind {
		switch name {
		case "ask_user", "submit_result", "custom_end":
			return llmv1.TerminalKind_TERMINAL_KIND_ALWAYS
		}
		return llmv1.TerminalKind_TERMINAL_KIND_NEVER
	})
	return g
}

func TestRoundGate_CustomAlwaysToolEndsTurn(t *testing.T) {
	g := testGate(true, nil)
	g.Announce([]string{"edit_file", "custom_end"})
	if g.Admit("edit_file") {
		t.Fatal("edit must not run when a declared-ALWAYS tool is in the round")
	}
	if !g.Admit("custom_end") {
		t.Fatal("custom_end must run")
	}
	if w, ended := g.Outcome(); w != "custom_end" || !ended {
		t.Fatalf("outcome = %q %v", w, ended)
	}
}

func TestRoundGate_AskUserAndEditTogether(t *testing.T) {
	var stops int32
	g := testGate(true, func() { atomic.AddInt32(&stops, 1) })
	g.Announce([]string{"edit_file", "ask_user"})
	if g.Admit("edit_file") {
		t.Fatal("edit must not run when ask_user is in the same round")
	}
	if !g.Admit("ask_user") {
		t.Fatal("ask_user must run")
	}
	g.Finish("ask_user")
	g.Finish("ask_user")
	if n := atomic.LoadInt32(&stops); n != 1 {
		t.Fatalf("stop calls = %d, want 1", n)
	}
}

func TestRoundGate_FirstTerminalWins(t *testing.T) {
	g := testGate(false, nil)
	if !g.Admit("ask_user") {
		t.Fatal("first terminal must run")
	}
	if g.Admit("submit_result") {
		t.Fatal("second terminal must be refused")
	}
	if w, _ := g.Outcome(); w != "ask_user" {
		t.Fatalf("outcome = %q", w)
	}
	// Hold mode: first terminal in message order wins.
	h := testGate(true, nil)
	h.Announce([]string{"submit_result", "ask_user"})
	if h.Admit("ask_user") || !h.Admit("submit_result") {
		t.Fatal("message-order first terminal must win")
	}
}

func TestRoundGate_LateCallsNotExecuted(t *testing.T) {
	g := testGate(false, nil)
	g.Admit("ask_user")
	g.Finish("ask_user")
	if g.Admit("edit_file") || g.Admit("submit_result") {
		t.Fatal("late calls must be refused")
	}
	if w, ended := g.Outcome(); w != "ask_user" || !ended {
		t.Fatalf("outcome changed: %q %v", w, ended)
	}
}

func TestRoundGate_HeldCallsReleasedOnAnnounce(t *testing.T) {
	g := testGate(true, nil)
	res := make(chan bool, 1)
	go func() { res <- g.Admit("edit_file") }()
	select {
	case <-res:
		t.Fatal("call was not held")
	case <-time.After(100 * time.Millisecond):
	}
	g.Announce([]string{"edit_file", "ask_user"})
	select {
	case ok := <-res:
		if ok {
			t.Fatal("edit must be refused")
		}
	case <-time.After(time.Second):
		t.Fatal("held call not released")
	}
}

func TestRoundGate_TimeoutFallsBackToArrivalOrder(t *testing.T) {
	g := testGate(true, nil)
	g.timeout = 50 * time.Millisecond
	if !g.Admit("edit_file") {
		t.Fatal("arrival order: non-terminal first must run")
	}
	if !g.Admit("ask_user") || g.Admit("submit_result") {
		t.Fatal("arrival order: first terminal wins")
	}
}

func TestRoundGate_HTTPRefusesNotExecuted(t *testing.T) {
	_, mgr, llm := mcpDisabledToolsHarnessWithLLM(t)
	mcp := New(Config{SessionRuntimes: mgr, LLM: llm})
	ht := httptest.NewServer(mcp.Handler())
	t.Cleanup(ht.Close)
	g, done := mcp.RegisterRoundGate(controlAgentID, false, nil)
	defer done()
	g.SetKindResolver(testGate(false, nil).kindOf)
	g.Admit("ask_user")
	_, env := postMCP(t, ht, controlAgentID, "tools/call", map[string]any{"name": disabledProbeTool, "arguments": map[string]any{}})
	if !strings.Contains(string(env.Result), NotExecutedText) || !strings.Contains(string(env.Result), "true") {
		t.Fatalf("result = %s", env.Result)
	}
}
