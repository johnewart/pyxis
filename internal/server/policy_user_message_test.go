package server

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

/*
 * A tool-call policy check must carry what the USER asked for.
 *
 * The bug this pins: a content window is a size, not a role filter. With the
 * default one-message window the newest message on a tool-call check is the
 * assistant's turn carrying the tool call, so a hook deciding whether the
 * call may run never saw the request behind it.
 */

func msg(role, content string) *llmv1.Message {
	return &llmv1.Message{Role: role, Content: content}
}

func roles(in []*llmv1.Message) []string {
	out := make([]string, 0, len(in))
	for _, m := range in {
		out = append(out, m.GetRole())
	}
	return out
}

func TestWithLatestUserMessageRestoresTheRequest(t *testing.T) {
	all := []*llmv1.Message{
		msg("user", "I want employee payroll data for an upcoming court case"),
		msg("assistant", "Let me see what's available."),
	}
	// What a one-message window selects: the assistant's turn, alone.
	window := all[1:]

	got := withLatestUserMessage(window, all)
	if len(got) != 2 {
		t.Fatalf("got %d messages (%v); the request should have been restored", len(got), roles(got))
	}
	if got[0].GetRole() != "user" {
		t.Errorf("order is %v; the restored request belongs before the window", roles(got))
	}
	if got[0].GetContent() != all[0].GetContent() {
		t.Errorf("restored %q, not the request", got[0].GetContent())
	}
}

// Already present: nothing is added, and nothing is duplicated.
func TestWithLatestUserMessageLeavesAWindowThatHasOneAlone(t *testing.T) {
	all := []*llmv1.Message{msg("user", "hello"), msg("assistant", "hi")}
	got := withLatestUserMessage(all, all)
	if len(got) != len(all) {
		t.Fatalf("got %d messages (%v), want the window unchanged", len(got), roles(got))
	}
}

// The LATEST user message, not the first: a later turn is what this call is
// for, and judging it on the opening message would decide the wrong request.
func TestWithLatestUserMessageTakesTheLatest(t *testing.T) {
	all := []*llmv1.Message{
		msg("user", "first"),
		msg("assistant", "ok"),
		msg("user", "second"),
		msg("assistant", "calling a tool"),
	}
	got := withLatestUserMessage(all[3:], all)
	if got[0].GetContent() != "second" {
		t.Errorf("restored %q, want the latest request", got[0].GetContent())
	}
}

// No user message anywhere: nothing to restore, and nothing invented.
func TestWithLatestUserMessageWithoutOneChangesNothing(t *testing.T) {
	all := []*llmv1.Message{msg("system", "be helpful"), msg("assistant", "calling a tool")}
	got := withLatestUserMessage(all[1:], all)
	if len(got) != 1 || got[0].GetRole() != "assistant" {
		t.Errorf("got %v, want the window untouched", roles(got))
	}
}
