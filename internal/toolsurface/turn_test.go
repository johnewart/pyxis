package toolsurface

import (
	"context"
	"errors"
	"testing"

	"github.com/johnewart/pyxis/coretools"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
)

type fakeRegistry struct{ defs []*llmv1.ToolDefinition }

func (f fakeRegistry) Snapshot() []*llmv1.ToolDefinition { return f.defs }

type fakeRuntimes struct {
	st SessionState
	ok bool
}

func (f fakeRuntimes) SessionState(context.Context, SessionRef) (SessionState, bool) {
	return f.st, f.ok
}

type fakeDispatcher struct{ called []string }

func (f *fakeDispatcher) Dispatch(_ context.Context, _ SessionRef, def *llmv1.ToolDefinition, _ ToolCall, _ bool) (string, error) {
	f.called = append(f.called, def.GetName())
	return "ran " + def.GetName(), nil
}

func def(name string, class llmv1.ToolClassification) *llmv1.ToolDefinition {
	return &llmv1.ToolDefinition{Name: name, Classification: class,
		Execution: &llmv1.ToolDefinition_InlineBuiltin{InlineBuiltin: &llmv1.ToolExecutionInlineBuiltin{}}}
}

// protectedBuiltin is a server definition registered as a built-in.
func protectedBuiltin(name string, class llmv1.ToolClassification) *llmv1.ToolDefinition {
	d := def(name, class)
	d.Protected = true
	return d
}

const schema = `{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`

func testSurface(st SessionState, ok bool) (*Surface, *fakeDispatcher) {
	q := llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY
	m := llmv1.ToolClassification_TOOL_CLASSIFICATION_MUTATION
	reg := fakeRegistry{defs: []*llmv1.ToolDefinition{
		def("read_code", q), def("write_file", m), protectedBuiltin(coretools.SetStatus, m), protectedBuiltin(coretools.AskUser, m),
		common.SubmitResultPlaceholder(),
	}}
	d := &fakeDispatcher{}
	return New(Deps{Registry: reg, Runtimes: fakeRuntimes{st: st, ok: ok}, Dispatcher: d}), d
}

func resultSpec() *llmv1.ResultSpec {
	return &llmv1.ResultSpec{JsonSchema: schema}
}

var ref = SessionRef{ID: "s1"}

func TestTurnScopedToolsOnlyOnTurn(t *testing.T) {
	ctx := context.Background()
	s, _ := testSurface(SessionState{}, true)

	if s.List(ctx, ref).Has(common.SubmitResultToolName) {
		t.Fatal("plain session list has submit_result")
	}

	plain, err := s.BeginTurn(ref, TurnOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plain.ForRound(ctx, RoundInfo{}).Has(common.SubmitResultToolName) {
		t.Fatal("turn without ResultSpec offers submit_result")
	}
	plain.End()

	rt, err := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	if err != nil {
		t.Fatal(err)
	}
	if !rt.ForRound(ctx, RoundInfo{}).Has(common.SubmitResultToolName) {
		t.Fatal("ResultSpec turn round lacks submit_result")
	}
	if !s.List(ctx, ref).Has(common.SubmitResultToolName) {
		t.Fatal("list during ResultSpec turn lacks submit_result")
	}
	if set := rt.ForRound(ctx, RoundInfo{Final: true}); set.Len() != 0 {
		t.Fatalf("wrap-up round offers %v", set.Names())
	}
	rt.End()
	if s.List(ctx, ref).Has(common.SubmitResultToolName) {
		t.Fatal("submit_result outlived its turn")
	}

	dis, err := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec(), DisableTools: true})
	if err != nil {
		t.Fatal(err)
	}
	defer dis.End()
	if dis.ForRound(ctx, RoundInfo{}).Len() != 0 || s.List(ctx, ref).Len() != 0 {
		t.Fatal("disable_tools turn offers tools")
	}
}

func TestRegisteredSubmitResultNeverListed(t *testing.T) {
	s, _ := testSurface(SessionState{Registered: []*llmv1.ToolDefinition{def(common.SubmitResultToolName, 0)}}, true)
	if s.List(context.Background(), ref).Has(common.SubmitResultToolName) {
		t.Fatal("a registered submit_result reached the list")
	}
}

func TestAssemblyPolicyDisabledAndCore(t *testing.T) {
	ctx := context.Background()
	sess := []*llmv1.ToolDefinition{def("mine", llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY)}

	s, _ := testSurface(SessionState{Registered: sess, PolicyName: PolicyProfileOnlyName}, true)
	set := s.List(ctx, ref)
	if set.Has("read_code") || !set.Has("mine") {
		t.Fatalf("profile_only names = %v", set.Names())
	}
	for _, n := range []string{coretools.SetStatus, coretools.AskUser} {
		if !set.Has(n) {
			t.Fatalf("core tool %s missing under profile_only", n)
		}
	}

	disabled := map[string]struct{}{"read_code": {}, coretools.SetStatus: {}, coretools.AskUser: {}}
	s, _ = testSurface(SessionState{Disabled: disabled}, true)
	set = s.List(ctx, ref)
	if set.Has("read_code") || set.Has(coretools.AskUser) {
		t.Fatalf("disabled tools listed: %v", set.Names())
	}
	if !set.Has(coretools.SetStatus) {
		t.Fatal("guaranteed core tool was excluded")
	}

	// Unknown session: bare server-wide merge.
	s, _ = testSurface(SessionState{}, false)
	if !s.List(ctx, ref).Has("write_file") {
		t.Fatal("unknown session lost server-wide tools")
	}
}

func TestReadOnlyAndPolicyFilter(t *testing.T) {
	ctx := context.Background()
	s, _ := testSurface(SessionState{}, true)
	tr, err := s.BeginTurn(ref, TurnOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.End()
	set := tr.ForRound(ctx, RoundInfo{})
	if set.Has("write_file") || !set.Has("read_code") || !set.Has(coretools.SetStatus) {
		t.Fatalf("read-only names = %v", set.Names())
	}

	tr2, _ := s.BeginTurn(ref, TurnOptions{
		FilterTools: func(_ context.Context, _ RoundInfo, in []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
			var out []*llmv1.ToolDefinition
			for _, d := range in {
				if d.GetName() != "read_code" {
					out = append(out, d)
				}
			}
			return out
		},
		ResultSpec: resultSpec(),
	})
	defer tr2.End()
	set = tr2.ForRound(ctx, RoundInfo{})
	if set.Has("read_code") || !set.Has(common.SubmitResultToolName) {
		t.Fatalf("policy filtered names = %v", set.Names())
	}
	// Policy filter is enforced at Call; the list does not apply it.
	if !s.List(ctx, ref).Has("read_code") {
		t.Fatal("list should not apply the policy filter")
	}
	if _, err := s.Call(ctx, ref, ToolCall{Name: "read_code"}); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("filtered tool callable: %v", err)
	}
}

func TestToolSetIsReadOnlyView(t *testing.T) {
	s, _ := testSurface(SessionState{}, true)
	set := s.List(context.Background(), ref)
	n := set.Len()
	defs := set.Definitions()
	defs[0].Name = "mutated"
	_ = append(defs, def("extra", 0))
	if set.Len() != n || set.Has("mutated") || set.Has("extra") {
		t.Fatal("ToolSet changed through Definitions()")
	}
}

func TestCallAcceptsExactlyListedNames(t *testing.T) {
	ctx := context.Background()
	s, d := testSurface(SessionState{}, true)
	tr, _ := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	defer tr.End()
	round := tr.ForRound(ctx, RoundInfo{})
	for _, n := range round.Names() {
		if n == common.SubmitResultToolName {
			continue
		}
		if _, err := s.Call(ctx, ref, ToolCall{Name: n}); err != nil {
			t.Fatalf("listed tool %s refused: %v", n, err)
		}
	}
	if len(d.called) != round.Len()-1 {
		t.Fatalf("dispatched %v", d.called)
	}
	if _, err := s.Call(ctx, ref, ToolCall{Name: "nope"}); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("unlisted tool: %v", err)
	}

	res, err := s.Call(ctx, ref, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":"x"}`})
	if err != nil || tr.Ended() {
		t.Fatalf("invalid submit: %+v %v", res, err)
	}
	res, err = s.Call(ctx, ref, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":1}`})
	if err != nil || !tr.Ended() {
		t.Fatalf("valid submit: %+v %v", res, err)
	}
	r, outcome := tr.Result(false)
	if outcome != "valid" || r.GetJson() != `{"n":1}` {
		t.Fatalf("result %v %s", r, outcome)
	}

	// A submission after acceptance must not change the recorded result.
	res, err = s.Call(ctx, ref, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":2}`})
	if err != nil || res.Content != ResultAlreadyRecordedMessage {
		t.Fatalf("late valid submit: %+v %v", res, err)
	}
	res, err = s.Call(ctx, ref, ToolCall{Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":"bad"}`})
	if err != nil || res.Content != ResultAlreadyRecordedMessage {
		t.Fatalf("late invalid submit: %+v %v", res, err)
	}
	r, outcome = tr.Result(false)
	if outcome != "valid" || r.GetJson() != `{"n":1}` {
		t.Fatalf("result changed after acceptance: %v %s", r, outcome)
	}

	final, _ := s.BeginTurn(SessionRef{ID: "s2"}, TurnOptions{})
	defer final.End()
	final.ForRound(ctx, RoundInfo{Final: true})
	if _, err := s.Call(ctx, SessionRef{ID: "s2"}, ToolCall{Name: "read_code"}); !errors.Is(err, ErrNotOffered) {
		t.Fatalf("call during wrap-up: %v", err)
	}
}
