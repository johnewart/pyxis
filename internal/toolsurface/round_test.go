package toolsurface

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"github.com/johnewart/pyxis/toolseam"
)

// roundDispatcher records executed tools. endsFor names tools whose result
// asks to end the turn; failFor maps a tool to the error it returns.
type roundDispatcher struct {
	called  []string
	endsFor map[string]bool
	failFor map[string]error
}

func (r *roundDispatcher) Dispatch(ctx context.Context, _ SessionRef, def *llmv1.ToolDefinition, _ ToolCall, _ bool) (string, error) {
	n := def.GetName()
	r.called = append(r.called, n)
	if err := r.failFor[n]; err != nil {
		return "", err
	}
	if r.endsFor[n] {
		toolseam.TurnControlFrom(ctx).RequestEnd(toolseam.EndTurnRequest{ToolName: n, Source: "test"})
	}
	return "ran " + n, nil
}

func kindDef(name string, k llmv1.TerminalKind) *llmv1.ToolDefinition {
	d := def(name, llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY)
	d.TerminalKind = k
	return d
}

func roundSurface(disp *roundDispatcher) *Surface {
	return New(Deps{
		Registry: fakeRegistry{defs: []*llmv1.ToolDefinition{
			kindDef("read_code", llmv1.TerminalKind_TERMINAL_KIND_NEVER),
			kindDef("edit_file", llmv1.TerminalKind_TERMINAL_KIND_NEVER),
			kindDef("ask_user", llmv1.TerminalKind_TERMINAL_KIND_ALWAYS),
			kindDef("hook", llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY),
			common.SubmitResultPlaceholder(),
		}},
		Runtimes:   fakeRuntimes{ok: true},
		Dispatcher: disp,
	})
}

func names(set ToolSet) []string {
	n := set.Names()
	sort.Strings(n)
	return n
}

func TestSubmitResultMidRoundFixesOutcome(t *testing.T) {
	ctx := context.Background()
	d := &roundDispatcher{}
	s := roundSurface(d)
	tr, err := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.End()
	tr.ForRound(ctx, RoundInfo{})
	tc := &toolseam.TurnControl{}
	res := tr.RunRound(toolseam.WithTurnControl(ctx, tc), []ToolCall{
		{ID: "1", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":1}`},
		{ID: "2", Name: "read_code"},
		{ID: "3", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":2}`},
	})
	if len(d.called) != 0 {
		t.Fatalf("dispatched %v", d.called)
	}
	if !strings.HasPrefix(res[1].Content, "Not executed") || res[1].Executed {
		t.Fatalf("read call = %+v", res[1])
	}
	if res[2].Content != ResultAlreadyRecordedMessage {
		t.Fatalf("second submit = %q", res[2].Content)
	}
	if !tc.EndRequested() || !tr.Ended() {
		t.Fatal("accepted submit_result did not end the turn through TurnControl")
	}
	// A later round changes nothing.
	late := tr.RunRound(ctx, []ToolCall{{ID: "4", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":3}`}})
	if !strings.HasPrefix(late[0].Content, "Not executed") {
		t.Fatalf("late submit = %q", late[0].Content)
	}
	r, outcome := tr.Result(false)
	if outcome != "valid" || r.GetJson() != `{"n":1}` {
		t.Fatalf("result %v %s", r, outcome)
	}
}

func TestTerminalConflictOffersOnlyThoseTools(t *testing.T) {
	ctx := context.Background()
	d := &roundDispatcher{}
	s := roundSurface(d)
	tr, _ := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	defer tr.End()
	tr.ForRound(ctx, RoundInfo{})
	res := tr.RunRound(ctx, []ToolCall{
		{ID: "1", Name: "ask_user"},
		{ID: "2", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":1}`},
		{ID: "3", Name: "read_code"},
	})
	if len(d.called) != 0 || tr.Ended() {
		t.Fatalf("conflict ran %v ended=%v", d.called, tr.Ended())
	}
	for _, r := range res {
		if !strings.Contains(r.Content, "Pick one") {
			t.Fatalf("result %q lacks pick-one text", r.Content)
		}
	}
	want := []string{"ask_user", common.SubmitResultToolName}
	if got := names(tr.ForRound(ctx, RoundInfo{})); !reflect.DeepEqual(got, want) {
		t.Fatalf("repair round offers %v, want %v", got, want)
	}
	// The restriction lasts one round.
	if got := tr.ForRound(ctx, RoundInfo{}); got.Len() <= 2 {
		t.Fatalf("restriction outlived its round: %v", got.Names())
	}
}

func TestAlwaysTerminalRunsOnlyTerminalCalls(t *testing.T) {
	ctx := context.Background()
	d := &roundDispatcher{}
	s := roundSurface(d)
	tr, _ := s.BeginTurn(ref, TurnOptions{})
	defer tr.End()
	tr.ForRound(ctx, RoundInfo{})
	tc := &toolseam.TurnControl{}
	res := tr.RunRound(toolseam.WithTurnControl(ctx, tc), []ToolCall{
		{ID: "1", Name: "ask_user"},
		{ID: "2", Name: "edit_file"},
		{ID: "3", Name: "ask_user"},
	})
	if !reflect.DeepEqual(d.called, []string{"ask_user", "ask_user"}) {
		t.Fatalf("dispatched %v", d.called)
	}
	if !strings.HasPrefix(res[1].Content, "Not executed") || strings.Contains(strings.ToLower(res[1].Content), "again") {
		t.Fatalf("edit result %q", res[1].Content)
	}
	if !tr.Ended() || !tc.EndRequested() {
		t.Fatal("ask_user did not end the turn")
	}
}

func TestInvalidSubmitRepairRound(t *testing.T) {
	ctx := context.Background()
	s := roundSurface(&roundDispatcher{})
	tr, _ := s.BeginTurn(ref, TurnOptions{ResultSpec: resultSpec()})
	defer tr.End()
	bad := []ToolCall{{ID: "1", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":"x"}`}}
	tr.ForRound(ctx, RoundInfo{})
	tr.RunRound(ctx, bad)
	if tr.Ended() {
		t.Fatal("ended on first invalid submit")
	}
	if got := names(tr.ForRound(ctx, RoundInfo{})); !reflect.DeepEqual(got, []string{common.SubmitResultToolName}) {
		t.Fatalf("repair round offers %v", got)
	}
	for i := 0; i < 3 && !tr.Ended(); i++ {
		tr.RunRound(ctx, bad)
		tr.ForRound(ctx, RoundInfo{})
	}
	if !tr.Ended() {
		t.Fatal("turn did not end at the retry limit")
	}
	r, outcome := tr.Result(false)
	if outcome != "invalid" || len(r.GetLastErrors().GetErrors()) == 0 {
		t.Fatalf("result %v %s", r, outcome)
	}
	if len(tr.LastErrors()) == 0 {
		t.Fatal("no last errors on the ended turn")
	}
}

// repairsUntilEnd counts repair rounds offered before the turn ends.
func repairsUntilEnd(t *testing.T, opts TurnOptions) int {
	t.Helper()
	ctx := context.Background()
	opts.ResultSpec = resultSpec()
	s := roundSurface(&roundDispatcher{})
	tr, _ := s.BeginTurn(ref, opts)
	defer tr.End()
	bad := []ToolCall{{ID: "1", Name: common.SubmitResultToolName, ArgumentsJSON: `{"n":"x"}`}}
	repairs := 0
	for i := 0; i < 20; i++ {
		set := tr.ForRound(ctx, RoundInfo{})
		if set.Len() == 1 {
			repairs++
		}
		tr.RunRound(ctx, bad)
		if tr.Ended() {
			return repairs
		}
	}
	t.Fatal("turn never ended")
	return 0
}

func TestRepairRetryLimitDefaultAndOverride(t *testing.T) {
	if got := repairsUntilEnd(t, TurnOptions{}); got != 3 {
		t.Fatalf("default repair rounds = %d, want 3", got)
	}
	if got := repairsUntilEnd(t, TurnOptions{MaxRepairRounds: 1}); got != 1 {
		t.Fatalf("override repair rounds = %d, want 1", got)
	}
}

func TestInvalidInputOnTerminalToolRepairsThenEnds(t *testing.T) {
	ctx := context.Background()
	d := &roundDispatcher{failFor: map[string]error{"ask_user": ErrInvalidInput}}
	s := roundSurface(d)
	tr, _ := s.BeginTurn(ref, TurnOptions{MaxRepairRounds: 1})
	defer tr.End()
	tr.ForRound(ctx, RoundInfo{})
	tr.RunRound(ctx, []ToolCall{{ID: "1", Name: "ask_user"}})
	if got := names(tr.ForRound(ctx, RoundInfo{})); !reflect.DeepEqual(got, []string{"ask_user"}) {
		t.Fatalf("repair round offers %v", got)
	}
	tr.RunRound(ctx, []ToolCall{{ID: "2", Name: "ask_user"}})
	if !tr.Ended() || tr.EndReason() == "" {
		t.Fatalf("ended=%v reason=%q", tr.Ended(), tr.EndReason())
	}
}

func TestBrokenTerminalToolEndsAndNeverToolDoesNot(t *testing.T) {
	ctx := context.Background()
	d := &roundDispatcher{failFor: map[string]error{"ask_user": errors.New("boom"), "edit_file": errors.New("disk full")}}
	s := roundSurface(d)
	tr, _ := s.BeginTurn(ref, TurnOptions{})
	tr.ForRound(ctx, RoundInfo{})
	tr.RunRound(ctx, []ToolCall{{ID: "1", Name: "edit_file"}})
	if tr.Ended() {
		t.Fatal("failed non-terminal tool ended the turn")
	}
	tr.RunRound(ctx, []ToolCall{{ID: "2", Name: "ask_user"}})
	if !tr.Ended() || !strings.Contains(tr.EndReason(), "boom") {
		t.Fatalf("ended=%v reason=%q", tr.Ended(), tr.EndReason())
	}
	tr.End()
}

func TestPossiblyTerminalWebhookThenRead(t *testing.T) {
	for _, ends := range []bool{true, false} {
		ctx := context.Background()
		d := &roundDispatcher{endsFor: map[string]bool{"hook": ends}}
		s := roundSurface(d)
		tr, _ := s.BeginTurn(ref, TurnOptions{})
		tr.ForRound(ctx, RoundInfo{})
		res := tr.RunRound(ctx, []ToolCall{{ID: "1", Name: "read_code"}, {ID: "2", Name: "hook"}})
		if !reflect.DeepEqual(d.called[:1], []string{"hook"}) {
			t.Fatalf("hook did not run first: %v", d.called)
		}
		ranRead := len(d.called) == 2 && d.called[1] == "read_code"
		if ends && (ranRead || !strings.HasPrefix(res[0].Content, "Not executed") || !tr.Ended()) {
			t.Fatalf("ends=true: called=%v res=%+v", d.called, res)
		}
		if !ends && (!ranRead || tr.Ended()) {
			t.Fatalf("ends=false: called=%v ended=%v", d.called, tr.Ended())
		}
		tr.End()
	}
}
