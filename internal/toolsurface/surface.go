// Package toolsurface is the single owner of tool assembly and dispatch: it
// decides which tools a session can see and call, for every surface (provider
// rounds, MCP tools/list, ListSessionTools) and every turn state.
//
// Providers receive an opaque ToolSet that only this package can build.
// Turn-scoped tools such as submit_result exist only as part of a Turn started
// with BeginTurn. The merge package under internal/ is importable only from
// here.
//
// One documented difference between surfaces: the policy FilterTools hook is
// applied to provider rounds (Turn.ForRound) and NOT to Surface.List, so MCP
// tools/list and ListSessionTools do not hide a tool the hook would remove from
// a round. The hook is enforced at Call: a call is accepted only if the tool is
// in what the turn's latest round offered. Every other difference is a bug.
//
// toolsurface must stay a leaf: it takes the registry, the tool hub, handlers
// and session runtimes by interface, so it never imports server, mcpserver,
// sessionmanager or toolexec.
package toolsurface

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface/internal/merge"
	"github.com/johnewart/pyxis/toolseam"
)

// ErrNotOffered is returned (wrapped) by Surface.Call for a tool that is not
// in the matching ToolSet.
var ErrNotOffered = errors.New("tool not offered")

// ErrReadOnlyPolicy is returned (wrapped) by Surface.Call for a registered tool
// that is not declared read-only while the session's read-only flag is on.
var ErrReadOnlyPolicy = errors.New("tool not permitted: session is read-only")

// SessionRef identifies the session a tool question is about. TenantID is used
// for tenant-scoped executor tools when the runtime lookup finds no session.
type SessionRef struct {
	ID       string
	TenantID string
}

// SessionState is what a session runtime contributes to assembly.
type SessionState struct {
	TenantID   string
	Registered []*llmv1.ToolDefinition
	Disabled   map[string]struct{}
	PolicyName string
	// ReadOnly offers only tools declared read_only=true.
	ReadOnly bool
}

// sessionReadOnly reports the session's read-only policy flag.
func (s *Surface) sessionReadOnly(ctx context.Context, ref SessionRef) bool {
	if s.deps.Runtimes == nil {
		return false
	}
	st, ok := s.deps.Runtimes.SessionState(ctx, ref)
	return ok && st.ReadOnly
}

// Runtimes looks up a session's runtime state. ok is false for an unknown or
// unloaded session, which then gets the bare server-wide merge with no policy.
type Runtimes interface {
	SessionState(ctx context.Context, ref SessionRef) (SessionState, bool)
}

// Registry is the server-wide tool registry.
type Registry interface {
	Snapshot() []*llmv1.ToolDefinition
}

// Executors is the tool hub's tenant-scoped executor tool source.
type Executors interface {
	ExecutorDefinitions(tenantID string) []*llmv1.ToolDefinition
}

// ToolCall is one model or client request to run a tool.
type ToolCall struct {
	ID            string
	Name          string
	ArgumentsJSON string
}

// Dispatcher runs a non-turn-scoped tool through the tool hub and handlers.
// def is the full (unredacted, unstripped) effective definition.
type Dispatcher interface {
	Dispatch(ctx context.Context, session SessionRef, def *llmv1.ToolDefinition, call ToolCall, readOnly bool) (string, error)
}

// Deps are the collaborators of a Surface. Registry, Executors and Runtimes
// may be nil; Dispatcher may be nil only if Call is never used for hub tools.
type Deps struct {
	Registry   Registry
	Executors  Executors
	Runtimes   Runtimes
	Dispatcher Dispatcher
}

// Surface assembles and dispatches tools.
type Surface struct {
	deps Deps

	mu    sync.Mutex
	turns map[turnKey]*Turn
}

// turnKey identifies an active turn. Sessions are scoped by tenant, so the same
// session id under two tenants is two sessions.
type turnKey struct{ tenant, id string }

func keyOf(ref SessionRef) turnKey {
	return turnKey{tenant: strings.TrimSpace(ref.TenantID), id: strings.TrimSpace(ref.ID)}
}

// New builds a Surface.
func New(deps Deps) *Surface {
	return &Surface{deps: deps, turns: map[turnKey]*Turn{}}
}

// effective is the one assembly: (core ∪ session ∪ server-wide?) − disabled,
// minus the reserved turn-scoped names. Definitions are full clones.
func (s *Surface) effective(ctx context.Context, ref SessionRef) []*llmv1.ToolDefinition {
	return dropReserved(merge.EffectiveDefinitions(s.request(ctx, ref)))
}

// snapshotDefs reads the registry once and returns the registered set (before
// the session's disabled-tool subtraction) and the effective set (after it).
func (s *Surface) snapshotDefs(ctx context.Context, ref SessionRef) (registered, effective []*llmv1.ToolDefinition) {
	req := s.request(ctx, ref)
	return dropReserved(merge.EffectiveDefinitions(req.WithoutDisabled())), dropReserved(merge.EffectiveDefinitions(req))
}

func dropReserved(all []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	out := all[:0]
	for _, d := range all {
		// A protected turn-scoped built-in (submit_result) exists only inside
		// a Turn and never reaches a session-wide surface.
		if isTurnScoped(d) {
			continue
		}
		out = append(out, d)
	}
	return out
}

// isTurnScoped reports whether d is a protected built-in with no execution
// binding: the turn handles its calls in-process, so it is offered only by a
// Turn that owns the matching handler.
func isTurnScoped(d *llmv1.ToolDefinition) bool {
	return d.GetProtected() && d.GetExecution() == nil
}

// Metadata returns the session's full effective definitions (unredacted,
// unstripped, execution metadata intact) for server-side dispatch decisions
// such as priority and timeouts. It is not a ToolSet: never hand it to a
// provider.
func (s *Surface) Metadata(ctx context.Context, ref SessionRef) []*llmv1.ToolDefinition {
	return s.effective(ctx, ref)
}

// Provenance is the effective set with each tool's origin.
func (s *Surface) Provenance(ctx context.Context, ref SessionRef) []Entry {
	return merge.Effective(s.request(ctx, ref))
}

// ClientTools wraps definitions a stateless Complete/CompleteStream caller sent
// with its request. They are forwarded to the provider as definitions only and
// never executed by llmd, so they are not part of any session's effective set.
//
// The surface checks them: nil definitions, unnamed tools, duplicate names and
// the reserved turn-scoped name submit_result are dropped.
func (s *Surface) ClientTools(defs []*llmv1.ToolDefinition) ToolSet {
	seen := map[string]struct{}{}
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		name := strings.TrimSpace(d.GetName())
		if d == nil || name == "" || isTurnScoped(d) {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, d)
	}
	return newToolSet(out)
}

func (s *Surface) request(ctx context.Context, ref SessionRef) merge.Request {
	var serverWide []*llmv1.ToolDefinition
	if s.deps.Registry != nil {
		serverWide = append(serverWide, s.deps.Registry.Snapshot()...)
	}
	tenant := strings.TrimSpace(ref.TenantID)
	var st SessionState
	ok := false
	if s.deps.Runtimes != nil {
		st, ok = s.deps.Runtimes.SessionState(ctx, ref)
	}
	if ok && st.TenantID != "" {
		tenant = st.TenantID
	}
	if tenant != "" && s.deps.Executors != nil {
		serverWide = append(serverWide, s.deps.Executors.ExecutorDefinitions(tenant)...)
	}
	if ok {
		return merge.NewRequest(serverWide, st.Registered, st.Disabled, merge.ParsePolicy(st.PolicyName))
	}
	return merge.NewRequest(serverWide, nil, nil, merge.InheritServerWide)
}

// ListOption adjusts Surface.List.
type ListOption func(*listConfig)

type listConfig struct{ readOnly bool }

// ListReadOnly drops workspace-mutating tools from the listing (an MCP
// bridge started read-only).
func ListReadOnly() ListOption { return func(c *listConfig) { c.readOnly = true } }

// List renders the tools a session can see right now: the set behind MCP
// tools/list and ListSessionTools. If a Turn is active for the session, the
// list reflects its state (disabled tools, read-only, ResultSpec's
// submit_result, wrap-up round). Policy FilterTools is NOT applied here: it is
// a per-round decision made by Turn.ForRound and enforced by Call, and that is
// the only difference between this list and a provider round.
func (s *Surface) List(ctx context.Context, session SessionRef, opts ...ListOption) ToolSet {
	var cfg listConfig
	for _, o := range opts {
		o(&cfg)
	}
	if t := s.activeTurn(session); t != nil {
		return t.render(ctx, false, cfg.readOnly)
	}
	defs := s.effective(ctx, session)
	if s.sessionReadOnly(ctx, session) {
		defs = merge.FilterDeclaredReadOnly(defs)
	}
	if cfg.readOnly {
		defs = merge.FilterForReadOnly(defs)
	}
	return newToolSet(merge.RedactSecretsForList(defs))
}

func filterSetReadOnly(set ToolSet) ToolSet {
	return newToolSet(merge.FilterForReadOnly(set.defs))
}

// ToolsDisabled reports whether sessionID has an active Turn started with
// DisableTools. MCP and hosts use it so "no tools" holds on every route.
func (s *Surface) ToolsDisabled(ref SessionRef) bool {
	t := s.activeTurn(ref)
	return t != nil && t.opts.DisableTools
}

// HasTurn reports whether sessionID has an active Turn.
func (s *Surface) HasTurn(ref SessionRef) bool { return s.activeTurn(ref) != nil }

func (s *Surface) activeTurn(ref SessionRef) *Turn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turns[keyOf(ref)]
}

// CallResult is the outcome of Surface.Call.
type CallResult struct {
	// Content is the tool result text for the model.
	Content string
}

// Call executes one tool call. It checks permission against the same assembly
// the listing uses (so it accepts exactly the names in the matching ToolSet),
// routes a turn-scoped tool to its Turn's handler and everything else to the
// Dispatcher.
func (s *Surface) Call(ctx context.Context, session SessionRef, call ToolCall, opts ...ListOption) (CallResult, error) {
	name := strings.TrimSpace(call.Name)
	t := s.activeTurn(session)
	var cfg listConfig
	for _, o := range opts {
		o(&cfg)
	}

	var permitted ToolSet
	readOnly := cfg.readOnly
	if t != nil {
		permitted = t.callable(ctx)
		readOnly = readOnly || t.opts.ReadOnly
		if cfg.readOnly {
			permitted = filterSetReadOnly(permitted)
		}
	} else {
		permitted = s.List(ctx, session, opts...)
	}
	if !permitted.Has(name) {
		if s.sessionReadOnly(ctx, session) {
			for _, d := range s.effective(ctx, session) {
				if strings.TrimSpace(d.GetName()) == name && !d.GetReadOnly() {
					return CallResult{}, fmt.Errorf("%w: %q", ErrReadOnlyPolicy, name)
				}
			}
		}
		return CallResult{}, fmt.Errorf("%w: %q", ErrNotOffered, name)
	}
	if t != nil && t.rs != nil && name == strings.TrimSpace(t.rs.def.GetName()) {
		return t.submit(ctx, call), nil
	}
	var def *llmv1.ToolDefinition
	var defs []*llmv1.ToolDefinition
	if t != nil {
		defs = t.snapshotEffective(ctx)
	} else {
		defs = s.effective(ctx, session)
	}
	for _, d := range defs {
		if strings.TrimSpace(d.GetName()) == name {
			def = d
			break
		}
	}
	if def == nil {
		return CallResult{}, fmt.Errorf("%w: %q", ErrNotOffered, name)
	}
	if s.deps.Dispatcher == nil {
		return CallResult{}, fmt.Errorf("toolsurface: no dispatcher configured for tool %q", name)
	}
	ctx = toolseam.WithTerminalKind(ctx, def.GetTerminalKind())
	content, err := s.deps.Dispatcher.Dispatch(ctx, session, def, call, readOnly)
	return CallResult{Content: content}, err
}
