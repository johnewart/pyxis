package toolsurface

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface/internal/merge"
)

// TurnOptions are the per-turn inputs to tool assembly.
type TurnOptions struct {
	// ResultSpec, when set, registers the turn-scoped submit_result tool and
	// its validating handler on the Turn.
	ResultSpec *llmv1.ResultSpec
	// ReadOnly drops workspace-mutating tools.
	ReadOnly bool
	// DisableTools offers (and accepts) no tools on any round.
	DisableTools bool
	// FinalRound makes every round of this turn a tool-less wrap-up round.
	// A single wrap-up round of a longer turn is marked with RoundInfo.Final.
	FinalRound bool
	// NoImageTools drops tools that return images (ToolDefinition.returns_images),
	// for a model with no image input. It is a func so a model learned mid-turn
	// to have no image input loses them on the next round.
	NoImageTools func() bool
	// FilterTools is the policy hook applied to each provider round's tools
	// (after read-only, before the turn-scoped tools are added). It must
	// return a subset; names not in the input are ignored.
	FilterTools func(ctx context.Context, round RoundInfo, tools []*llmv1.ToolDefinition) []*llmv1.ToolDefinition
	// OnCorrection is called for each rejected submit_result submission.
	OnCorrection func()
	// MaxRepairRounds is how many repair rounds a turn gets after invalid
	// terminal-tool input before it ends. 0 means DefaultMaxRepairRounds
	// (or, for submit_result, the ResultSpec's own max_corrections).
	MaxRepairRounds int
}

// DefaultMaxRepairRounds is the repair-round limit when TurnOptions sets none.
const DefaultMaxRepairRounds = 3

// RoundInfo describes one provider round of a turn.
type RoundInfo struct {
	Index int
	// Final marks the tool-less wrap-up round.
	Final bool
}

// Turn is one chat turn's tool state. Turn-scoped tools exist only here.
type Turn struct {
	s       *Surface
	session SessionRef
	opts    TurnOptions

	mu      sync.Mutex
	rs      *resultSubmission
	final   bool
	resultSuppressed bool

	// Round outcome state (see round.go). Once ended is set it never changes.
	ended      bool
	endReason  string
	endErrors  []string // last validation errors when the end was a failure
	repairOnly []string // tools the next ForRound offers alone
	repairs    int      // repair rounds started for non-submit_result causes
	offered *ToolSet // set offered by the latest ForRound; nil before the first

	// Snapshot taken by the latest ForRound; nil before the first.
	snapRegistered []*llmv1.ToolDefinition // before disabled, read-only and policy filters
	snapEffective  []*llmv1.ToolDefinition // after disabled; used for dispatch
	registered     *ToolSet
}

func cloneDefs(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		out = append(out, proto.Clone(d).(*llmv1.ToolDefinition))
	}
	return out
}

// snapshotEffective returns clones of the latest round's effective definitions,
// or a live read before any round.
func (t *Turn) snapshotEffective(ctx context.Context) []*llmv1.ToolDefinition {
	t.mu.Lock()
	snap := t.snapEffective
	t.mu.Unlock()
	if snap != nil {
		return cloneDefs(snap)
	}
	return t.s.effective(ctx, t.session)
}

// ResultToolSuppressed reports whether the turn requires a result tool that
// the latest ForRound's policy filter removed from the offered tools.
func (t *Turn) ResultToolSuppressed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.rs != nil && t.resultSuppressed
}

// RoundSets returns the latest round's registered set (before the disabled,
// read-only and policy filters) and offered set. Both are empty before the
// first ForRound.
func (t *Turn) RoundSets() (registered, offered ToolSet) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.registered != nil {
		registered = *t.registered
	}
	if t.offered != nil {
		offered = *t.offered
	}
	return registered, offered
}

// BeginTurn starts a turn for session and makes it the session's active turn,
// so List and Call (including MCP) see its state. Call End when the turn
// finishes. An invalid ResultSpec is an InvalidArgument error.
func (s *Surface) BeginTurn(session SessionRef, opts TurnOptions) (*Turn, error) {
	t := &Turn{s: s, session: session, opts: opts, final: opts.FinalRound}
	if opts.ResultSpec != nil {
		rs, err := newResultSubmission(opts.ResultSpec)
		if err != nil {
			return nil, err
		}
		if opts.MaxRepairRounds > 0 {
			rs.max = opts.MaxRepairRounds
		}
		t.rs = rs
	}
	s.mu.Lock()
	s.turns[keyOf(session)] = t
	s.mu.Unlock()
	return t, nil
}

// End deregisters the turn. Safe to call more than once.
func (t *Turn) End() {
	id := keyOf(t.session)
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if t.s.turns[id] == t {
		delete(t.s.turns, id)
	}
}

// ForRound returns the tools offered to the provider for one round: the
// effective set, read-only filtered, policy filtered, plus the turn-scoped
// tools. A wrap-up round or a disabled-tools turn gets an empty set.
func (t *Turn) ForRound(ctx context.Context, info RoundInfo) ToolSet {
	t.mu.Lock()
	t.final = t.opts.FinalRound || info.Final
	t.resultSuppressed = false
	t.mu.Unlock()
	regDefs, effDefs := t.s.snapshotDefs(ctx, t.session)
	regSet := newToolSet(merge.RedactSecretsForList(cloneDefs(regDefs)))
	set := t.renderFrom(ctx, cloneDefs(effDefs), true, t.opts.ReadOnly, info)
	t.mu.Lock()
	only := t.repairOnly
	t.repairOnly = nil
	if len(only) > 0 {
		set = newToolSet(keepNames(set.defs, only))
	}
	t.snapRegistered = regDefs
	t.snapEffective = effDefs
	t.registered = &regSet
	t.offered = &set
	t.mu.Unlock()
	return set
}

// render assembles the turn's set. applyPolicy runs the FilterTools hook.
func (t *Turn) render(ctx context.Context, applyPolicy, readOnly bool, rounds ...RoundInfo) ToolSet {
	t.mu.Lock()
	final := t.final
	t.mu.Unlock()
	if t.opts.DisableTools || final {
		return ToolSet{}
	}
	return t.renderFrom(ctx, t.s.effective(ctx, t.session), applyPolicy, readOnly, rounds...)
}

// renderFrom derives the set from defs, which it may modify.
func (t *Turn) renderFrom(ctx context.Context, defs []*llmv1.ToolDefinition, applyPolicy, readOnly bool, rounds ...RoundInfo) ToolSet {
	t.mu.Lock()
	final := t.final
	t.mu.Unlock()
	if t.opts.DisableTools || final {
		return ToolSet{}
	}
	if readOnly || t.opts.ReadOnly {
		defs = merge.FilterForReadOnly(defs)
	}
	if t.s.sessionReadOnly(ctx, t.session) {
		defs = merge.FilterDeclaredReadOnly(defs)
	}
	if t.opts.NoImageTools != nil && t.opts.NoImageTools() {
		defs = withoutImageTools(defs)
	}
	if applyPolicy && t.opts.FilterTools != nil {
		var info RoundInfo
		if len(rounds) > 0 {
			info = rounds[0]
		}
		withResult := defs
		if t.rs != nil {
			withResult = append(append([]*llmv1.ToolDefinition{}, defs...), t.rs.def)
		}
		defs = keepNamed(withResult, t.opts.FilterTools(ctx, info, stripForProvider(withResult)))
		if t.rs != nil {
			name := strings.TrimSpace(t.rs.def.GetName())
			kept := false
			for _, d := range defs {
				if strings.TrimSpace(d.GetName()) == name {
					kept = true
					break
				}
			}
			t.mu.Lock()
			t.resultSuppressed = !kept
			t.mu.Unlock()
			defs = merge.RedactSecretsForList(defs)
			return newToolSet(defs)
		}
	}
	defs = merge.RedactSecretsForList(defs)
	if t.rs != nil {
		defs = append(defs, t.rs.def)
	}
	return newToolSet(defs)
}

// callable is the set Call accepts: what the latest round offered, or, before
// any round, what the listing shows.
func (t *Turn) callable(ctx context.Context) ToolSet {
	t.mu.Lock()
	offered := t.offered
	t.mu.Unlock()
	if offered != nil {
		return *offered
	}
	return t.render(ctx, false, t.opts.ReadOnly)
}

// ResultAlreadyRecordedMessage answers a submit_result that arrives after the
// turn's result was decided (accepted, or the correction limit exceeded).
const ResultAlreadyRecordedMessage = "Not executed: the result for this turn is already recorded; this submission was ignored."

// submit runs the turn-scoped submit_result handler. Accepting a result or
// exceeding the correction limit ends the turn through TurnControl.RequestEnd;
// a rejected result starts a repair round that offers only submit_result.
// Once the turn's outcome is fixed, later submissions change nothing.
func (t *Turn) submit(ctx context.Context, call ToolCall) CallResult {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ended || t.rs.accepted || t.rs.invalid {
		return CallResult{Content: ResultAlreadyRecordedMessage}
	}
	name := strings.TrimSpace(t.rs.def.GetName())
	content := t.rs.submit(call.ArgumentsJSON, t.opts.OnCorrection)
	switch {
	case t.rs.accepted:
		t.endLocked(ctx, "result_accepted", "submit_result accepted", name, call.ID, nil)
	case t.rs.invalid:
		t.endLocked(ctx, "retry_limit", fmt.Sprintf("submit_result rejected after %d repair rounds", t.rs.max), name, call.ID, t.rs.lastErrors)
	default:
		repairRounds.WithLabelValues("invalid_input").Inc()
		t.repairOnly = []string{name}
	}
	return CallResult{Content: content}
}

// Ended reports whether the turn's outcome is fixed: a terminal tool ended
// it, submit_result was accepted, or a failure ended it.
func (t *Turn) Ended() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ended
}

// EndReason returns why the turn ended, "" while it has not.
func (t *Turn) EndReason() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.endReason
}

// RecoverFromText tries the final assistant text as the turn's result. It
// reports whether the text was a valid result. False for a turn without a
// ResultSpec or one already decided.
func (t *Turn) RecoverFromText(text string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rs == nil || t.rs.accepted || t.rs.invalid {
		return false
	}
	return t.rs.recoverFromText(text)
}

// TakeNudge returns the one follow-up message that tells the model to call
// submit_result, and true, the first time it is due. It returns "", false
// after that, for a turn without a ResultSpec, or one already decided.
func (t *Turn) TakeNudge() (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rs == nil || t.rs.accepted || t.rs.invalid || t.rs.nudged {
		return "", false
	}
	t.rs.nudged = true
	return ResultNudgeMessage, true
}

// Result builds the turn's TurnResult and its metrics outcome label. It
// returns nil, "" for a turn started without a ResultSpec.
func (t *Turn) Result(canceled bool) (*llmv1.TurnResult, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.rs == nil {
		return nil, ""
	}
	return t.rs.turnResult(canceled)
}

// keepNames returns the entries of defs whose names are in names.
func keepNames(defs []*llmv1.ToolDefinition, names []string) []*llmv1.ToolDefinition {
	want := make(map[string]struct{}, len(names))
	for _, n := range names {
		want[strings.TrimSpace(n)] = struct{}{}
	}
	out := make([]*llmv1.ToolDefinition, 0, len(names))
	for _, d := range defs {
		if _, ok := want[strings.TrimSpace(d.GetName())]; ok {
			out = append(out, d)
		}
	}
	return out
}

// withoutImageTools returns defs without the tools that return images.
func withoutImageTools(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if d.GetReturnsImages() {
			continue
		}
		out = append(out, d)
	}
	return out
}

// keepNamed returns the entries of defs whose names appear in allowed.
func keepNamed(defs, allowed []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	keep := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		keep[strings.TrimSpace(a.GetName())] = struct{}{}
	}
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if _, ok := keep[strings.TrimSpace(d.GetName())]; ok {
			out = append(out, d)
		}
	}
	return out
}

