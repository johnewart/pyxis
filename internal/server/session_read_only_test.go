package server

import (
	"errors"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/agentprofile"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

func newReadOnlyPolicySession(t *testing.T, sid string) (*agentProfileFixture, toolsurface.SessionRef) {
	t.Helper()
	f := newAgentProfileFixture(t, agentprofile.Profile{
		ID:            "ro-profile",
		Name:          "RO",
		LlmProviderID: "provider_a",
		DefaultModel:  "model-a",
	})
	for _, td := range []*llmv1.ToolDefinition{
		{Name: "ro_reader", Description: "reads", ParametersSchemaJson: `{"type":"object","properties":{}}`, ReadOnly: true},
		{Name: "rw_writer", Description: "writes", ParametersSchemaJson: `{"type":"object","properties":{}}`},
	} {
		if err := f.srv.Tools.Register(td); err != nil {
			t.Fatalf("register %q: %v", td.GetName(), err)
		}
	}
	ctx := agentProfileCtx()
	createSessionFromProfile(t, f, ctx, &llmv1.CreateSessionFromAgentProfileRequest{
		AgentProfileId: "ro-profile",
		SessionId:      sid,
	})
	return f, f.srv.surfaceRef(ctx, sid)
}

func roundNames(t *testing.T, f *agentProfileFixture, ref toolsurface.SessionRef) (registered, offered []string) {
	t.Helper()
	turn, err := f.srv.toolSurface().BeginTurn(ref, toolsurface.TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	offeredSet := turn.ForRound(agentProfileCtx(), toolsurface.RoundInfo{})
	reg, _ := turn.RoundSets()
	return toolDefNames(reg.ProviderDefinitions()), toolDefNames(offeredSet.ProviderDefinitions())
}

func roNamesInclude(names []string, n string) bool {
	for _, x := range names {
		if x == n {
			return true
		}
	}
	return false
}

func TestReadOnlySession_OffersOnlyReadOnlyTools(t *testing.T) {
	const sid = "ro-offer"
	f, ref := newReadOnlyPolicySession(t, sid)
	regBefore, _ := roundNames(t, f, ref)
	if err := f.srv.SetSessionReadOnly(agentProfileCtx(), sid, true); err != nil {
		t.Fatal(err)
	}
	reg, offered := roundNames(t, f, ref)
	if len(offered) != 1 || offered[0] != "ro_reader" {
		t.Fatalf("offered = %v, want only ro_reader", offered)
	}
	if len(reg) != len(regBefore) || !roNamesInclude(reg, "rw_writer") {
		t.Fatalf("registered set changed: before %v after %v", regBefore, reg)
	}
}

func TestReadOnlySession_RefusesMutationToolCall(t *testing.T) {
	const sid = "ro-call"
	f, ref := newReadOnlyPolicySession(t, sid)
	if err := f.srv.SetSessionReadOnly(agentProfileCtx(), sid, true); err != nil {
		t.Fatal(err)
	}
	turn, err := f.srv.toolSurface().BeginTurn(ref, toolsurface.TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer turn.End()
	turn.ForRound(agentProfileCtx(), toolsurface.RoundInfo{})
	_, err = f.srv.toolSurface().Call(agentProfileCtx(), ref, toolsurface.ToolCall{ID: "1", Name: "rw_writer", ArgumentsJSON: `{}`})
	if !errors.Is(err, toolsurface.ErrReadOnlyPolicy) {
		t.Fatalf("err = %v, want ErrReadOnlyPolicy", err)
	}
	if !isReadOnlyPolicy(err) || isNotOffered(err) {
		t.Fatalf("policy error misclassified: %v", err)
	}
	if turn.Ended() || !f.srv.toolSurface().HasTurn(ref) {
		t.Fatal("turn ended after a read-only policy refusal")
	}
}

func TestReadOnlySession_FlagOffOffersAllTools(t *testing.T) {
	const sid = "ro-off"
	f, ref := newReadOnlyPolicySession(t, sid)
	_, allBefore := roundNames(t, f, ref)
	if err := f.srv.SetSessionReadOnly(agentProfileCtx(), sid, true); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.SetSessionReadOnly(agentProfileCtx(), sid, false); err != nil {
		t.Fatal(err)
	}
	_, offered := roundNames(t, f, ref)
	if len(offered) != len(allBefore) || !roNamesInclude(offered, "rw_writer") || !roNamesInclude(offered, "ro_reader") {
		t.Fatalf("offered = %v, want %v", offered, allBefore)
	}
}
