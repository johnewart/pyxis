package toolsurface

import (
	"context"
	"errors"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolseam"
)

// ErrInvalidInput is returned (wrapped) by a Dispatcher when a tool rejected
// its input before doing any work. For a terminal tool the turn continues with
// a repair round that offers only that tool.
var ErrInvalidInput = errors.New("tool input invalid")

// RoundPlan says what a round's calls do. Index values refer to the calls
// slice given to PlanRound.
type RoundPlan struct {
	// Run lists the calls to execute, in order. The first Possibly entries are
	// POSSIBLY terminal calls: when one of them ends the turn, the rest of Run
	// must not be executed (see ShouldStop).
	Run      []int
	Possibly int
	// Skip maps a call that must not run to the tool result it gets.
	Skip map[int]string
	// Conflict is set when calls of two different terminal tools were made.
	Conflict bool
}

// ShouldStop reports whether the remaining Run entries from position k must
// be skipped because a POSSIBLY terminal call ended the turn.
func (p RoundPlan) ShouldStop(k int, ended bool) bool {
	return ended && p.Possibly > 0 && k == p.Possibly
}

func notExecutedEnded(tool string) string {
	return fmt.Sprintf("Not executed: the turn ended with the %s call in this round.", tool)
}

const notExecutedAlreadyEnded = "Not executed: the turn has already ended."

// kindOf returns the declared terminal kind of the tool name for this turn.
func (t *Turn) kindOf(ctx context.Context, name string) llmv1.TerminalKind {
	name = strings.TrimSpace(name)
	if t.rs != nil && name == strings.TrimSpace(t.rs.def.GetName()) {
		return t.rs.def.GetTerminalKind()
	}
	for _, d := range t.snapshotEffective(ctx) {
		if strings.TrimSpace(d.GetName()) == name {
			return d.GetTerminalKind()
		}
	}
	return llmv1.TerminalKind_TERMINAL_KIND_NEVER
}

// PlanRound decides, before anything runs, which of a round's calls execute:
//
//  1. calls of two different terminal tools (ALWAYS or POSSIBLY) are a
//     conflict: nothing runs, each call gets a "pick one" result and the next
//     ForRound offers only those tools;
//  2. with an ALWAYS call, only that tool's calls run; the others get
//     "Not executed";
//  3. POSSIBLY calls run first (the caller stops after them if the turn ended);
//  4. several calls of the same terminal tool all run.
//
// Once the turn has ended, every call is "Not executed".
func (t *Turn) PlanRound(ctx context.Context, calls []ToolCall) RoundPlan {
	plan := RoundPlan{Skip: map[int]string{}}
	t.mu.Lock()
	ended := t.ended
	t.mu.Unlock()
	if ended {
		for i := range calls {
			plan.Skip[i] = notExecutedAlreadyEnded
		}
		return plan
	}
	kinds := make([]llmv1.TerminalKind, len(calls))
	var terminal []string
	seen := map[string]bool{}
	hasAlways := false
	for i, c := range calls {
		kinds[i] = t.kindOf(ctx, c.Name)
		if kinds[i] == llmv1.TerminalKind_TERMINAL_KIND_NEVER {
			continue
		}
		if kinds[i] == llmv1.TerminalKind_TERMINAL_KIND_ALWAYS {
			hasAlways = true
		}
		n := strings.TrimSpace(c.Name)
		if !seen[n] {
			seen[n] = true
			terminal = append(terminal, n)
		}
	}
	if len(terminal) > 1 {
		plan.Conflict = true
		msg := fmt.Sprintf("Nothing was run: this round called more than one tool that ends the turn (%s). "+
			"Pick one of them and call only it.", strings.Join(terminal, ", "))
		for i := range calls {
			plan.Skip[i] = msg
		}
		t.mu.Lock()
		t.repairLocked(ctx, "terminal_conflict", "conflicting terminal calls: "+strings.Join(terminal, ", "), terminal, nil)
		t.mu.Unlock()
		return plan
	}
	switch {
	case hasAlways:
		for i := range calls {
			if kinds[i] == llmv1.TerminalKind_TERMINAL_KIND_ALWAYS {
				plan.Run = append(plan.Run, i)
			} else {
				plan.Skip[i] = notExecutedEnded(terminal[0])
			}
		}
	case len(terminal) == 1:
		for i := range calls {
			if kinds[i] == llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY {
				plan.Run = append(plan.Run, i)
			}
		}
		plan.Possibly = len(plan.Run)
		for i := range calls {
			if kinds[i] != llmv1.TerminalKind_TERMINAL_KIND_POSSIBLY {
				plan.Run = append(plan.Run, i)
			}
		}
	default:
		for i := range calls {
			plan.Run = append(plan.Run, i)
		}
	}
	return plan
}

// repairLocked counts one repair round for a cause other than submit_result's
// own validation and either restricts the next ForRound to only, or, past the
// retry limit, ends the turn. t.mu must be held.
func (t *Turn) repairLocked(ctx context.Context, cause, reason string, only []string, errs []string) {
	limit := t.opts.MaxRepairRounds
	if limit <= 0 {
		limit = DefaultMaxRepairRounds
	}
	t.repairs++
	if t.repairs > limit {
		t.endLocked(ctx, "retry_limit", fmt.Sprintf("%s (repeated after %d repair rounds)", reason, limit), strings.Join(only, ","), "", errs)
		return
	}
	repairRounds.WithLabelValues(cause).Inc()
	t.repairOnly = append([]string(nil), only...)
}

// endLocked fixes the turn's outcome and records the end on the context's
// TurnControl. The first end wins; later ones change nothing. t.mu must be held.
func (t *Turn) endLocked(ctx context.Context, label, reason, tool, callID string, errs []string) {
	if t.ended {
		return
	}
	t.ended = true
	t.endReason = reason
	t.endErrors = append([]string(nil), errs...)
	t.repairOnly = nil
	turnEnds.WithLabelValues(label).Inc()
	tc := toolseam.TurnControlFrom(ctx)
	if !tc.EndRequested() {
		tc.RequestEnd(toolseam.EndTurnRequest{ToolCallID: callID, ToolName: tool, Source: "surface", Reason: reason})
	}
}

// ObserveEnd fixes the turn's outcome when a tool of this round asked to end
// it through tc, and reports whether the turn has ended.
func (t *Turn) ObserveEnd(tc *toolseam.TurnControl) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.ended {
		if r, ok := tc.First(); ok {
			t.ended = true
			t.endReason = "terminal tool " + r.ToolName + " ended the turn"
			if r.Reason != "" {
				t.endReason = r.Reason
			}
			t.repairOnly = nil
			turnEnds.WithLabelValues("terminal_tool").Inc()
		}
	}
	return t.ended
}

// LastErrors returns the validation errors recorded when the turn ended in a
// failure, nil otherwise.
func (t *Turn) LastErrors() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.endErrors...)
}

// RoundResult is the outcome of one call of a round.
type RoundResult struct {
	Call ToolCall
	// Executed is false for a call that was skipped; Content then holds the
	// "Not executed" or "pick one" text.
	Executed bool
	Content  string
	Err      error
}

// RunRound plans and runs one round's calls through Surface.Call, applying the
// terminal-kind rules and the outcomes of terminal tools:
//
//   - invalid input (ErrInvalidInput) means the tool did not run: the next
//     ForRound offers only that tool, up to the retry limit, then the turn ends;
//   - a failure of an ALWAYS terminal tool ends the turn with the reason;
//   - a failure of any other tool never ends the turn.
func (t *Turn) RunRound(ctx context.Context, calls []ToolCall) []RoundResult {
	tc := toolseam.TurnControlFrom(ctx)
	if tc == nil {
		tc = &toolseam.TurnControl{}
		ctx = toolseam.WithTurnControl(ctx, tc)
	}
	out := make([]RoundResult, len(calls))
	for i, c := range calls {
		out[i].Call = c
	}
	plan := t.PlanRound(ctx, calls)
	for i, msg := range plan.Skip {
		out[i].Content = msg
	}
	for k, idx := range plan.Run {
		if plan.ShouldStop(k, t.ObserveEnd(tc)) {
			for _, rest := range plan.Run[k:] {
				out[rest].Content = notExecutedEnded(calls[plan.Run[0]].Name)
			}
			break
		}
		c := calls[idx]
		kind := t.kindOf(ctx, c.Name)
		res, err := t.s.Call(ctx, t.session, c)
		out[idx].Executed = err == nil || !(errors.Is(err, ErrNotOffered) || errors.Is(err, ErrReadOnlyPolicy))
		out[idx].Content, out[idx].Err = res.Content, err
		t.afterCall(ctx, kind, c, err)
	}
	t.ObserveEnd(tc)
	return out
}

// afterCall applies the outcome of a terminal tool's call to the turn.
func (t *Turn) afterCall(ctx context.Context, kind llmv1.TerminalKind, c ToolCall, err error) {
	if kind == llmv1.TerminalKind_TERMINAL_KIND_NEVER {
		return
	}
	if t.rs != nil && strings.TrimSpace(c.Name) == strings.TrimSpace(t.rs.def.GetName()) {
		return // submit_result decided its own outcome in submit
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case err == nil:
		if kind == llmv1.TerminalKind_TERMINAL_KIND_ALWAYS {
			t.endLocked(ctx, "terminal_tool", "terminal tool "+c.Name+" ended the turn", c.Name, c.ID, nil)
		}
	case errors.Is(err, ErrNotOffered), errors.Is(err, ErrReadOnlyPolicy):
		// The tool never ran and was never valid here; nothing to repair.
	case errors.Is(err, ErrInvalidInput):
		t.repairLocked(ctx, "invalid_input", fmt.Sprintf("%s rejected its input: %v", c.Name, err), []string{c.Name}, []string{err.Error()})
	case kind == llmv1.TerminalKind_TERMINAL_KIND_ALWAYS:
		t.endLocked(ctx, "tool_broken", fmt.Sprintf("terminal tool %s failed: %v", c.Name, err), c.Name, c.ID, []string{err.Error()})
	}
}
