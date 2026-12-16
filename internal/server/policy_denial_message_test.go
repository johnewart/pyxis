package server

import (
	"context"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/policyhook"
)

/*
 * A turn refused by policy has to REACH THE PERSON WHO ASKED.
 *
 * The bug these pin: the server kept only Verdict.Reason -- a token for
 * metrics -- and dropped Verdict.UserMessage, then ended the turn with
 * AssistantTurnFailed and a PermissionDenied status. A hook that had written
 * an explanation had nowhere to put it, so the requester saw an error or an
 * empty reply, and a purpose check that worked perfectly looked like a broken
 * agent.
 *
 * It is also why turn-level refusal could not be used at all: a hook that
 * cannot say why it refused is worse than one that waits and refuses the
 * first tool call, where the text does travel.
 */

// assistantText is everything the turn streamed as assistant prose.
func assistantText(frames []*llmv1.ConversationStreamFrame) string {
	var b strings.Builder
	for _, f := range frames {
		if d := f.GetAssistantTextDelta(); d != nil {
			b.WriteString(d.GetDelta())
		}
	}
	return b.String()
}

func finishReasons(frames []*llmv1.ConversationStreamFrame) []string {
	var out []string
	for _, f := range frames {
		if x := f.GetAssistantTurnFinished(); x != nil {
			out = append(out, x.GetFinishReason())
		}
	}
	return out
}

// The authored message is what the requester reads, and the turn ends
// normally rather than as a transport failure.
func TestPolicyDenyLLMCallDeliversTheAuthoredMessage(t *testing.T) {
	const authored = "This integration exists for collections. Collecting records for " +
		"a court case is legal discovery, which it cannot act for."

	be := &policyScriptBackend{}
	hooks := policyhook.Funcs{CheckLLMCallFn: func(context.Context, policyhook.LLMCallRequest) (policyhook.Verdict, error) {
		return policyhook.Verdict{
			Decision:    policyhook.DecisionDeny,
			Reason:      "purpose_unreachable",
			UserMessage: authored,
		}, nil
	}}

	var executed int32
	res := runPolicyTurn(t, hooks, be, &executed)

	// Still a total refusal: no provider call was made.
	if got := be.callCount(); got != 0 {
		t.Fatalf("backend called %d times after DENY, want 0", got)
	}
	if got := assistantText(res.frames); !strings.Contains(got, authored) {
		t.Errorf("the requester was not shown the refusal; assistant text = %q", got)
	}
	if len(res.failed) != 0 {
		t.Errorf("the turn failed instead of ending with the explanation: %v", res.failed)
	}
	if got := finishReasons(res.frames); len(got) != 1 || got[0] != policyDeniedFinishReason {
		t.Errorf("finish reasons = %v, want one %q", got, policyDeniedFinishReason)
	}
}

/*
 * With no authored message, nothing is invented.
 *
 * A bare reason is an operator's token, not an explanation, and dressing it
 * up as the assistant's own words would misreport who said it. The old
 * failure path stands -- TestPolicyDenyLLMCallEndsTurn covers it -- and this
 * pins the half that matters here: no prose is put in the assistant's mouth.
 */
func TestPolicyDenyLLMCallWithoutAMessageSaysNothingAsTheAssistant(t *testing.T) {
	be := &policyScriptBackend{}
	hooks := policyhook.Funcs{CheckLLMCallFn: func(context.Context, policyhook.LLMCallRequest) (policyhook.Verdict, error) {
		return policyhook.Verdict{Decision: policyhook.DecisionDeny, Reason: "budget exceeded by policy"}, nil
	}}

	var executed int32
	res := runPolicyTurn(t, hooks, be, &executed)

	if got := assistantText(res.frames); got != "" {
		t.Errorf("assistant text = %q, want none when the hook authored nothing", got)
	}
	if len(res.failed) == 0 {
		t.Error("no AssistantTurnFailed frame; a denial with no prose still fails the turn")
	}
}

/*
 * The hook is asked about the REQUEST.
 *
 * A turn check exists to judge what the user asked for. The window it is
 * handed is a size, not a filter on role, so the latest user message is
 * restored into it -- the same guarantee the tool-call path makes. Without
 * this a purpose hook is handed a system prompt and a tool name and scores
 * nothing, which is the failure that started all of this.
 */
func TestPolicyCheckLLMSeesTheUserRequest(t *testing.T) {
	var seen []*llmv1.Message
	be := &policyScriptBackend{}
	hooks := policyhook.Funcs{CheckLLMCallFn: func(_ context.Context, r policyhook.LLMCallRequest) (policyhook.Verdict, error) {
		seen = r.Messages
		return policyhook.Verdict{Decision: policyhook.DecisionAllow}, nil
	}}

	var executed int32
	runPolicyTurn(t, hooks, be, &executed)

	var found bool
	for _, m := range seen {
		if m.GetRole() == "user" && strings.Contains(m.GetContent(), "go") {
			found = true
		}
	}
	if !found {
		t.Errorf("the hook never saw the user's request: %s", dumpMessages(seen))
	}
}
