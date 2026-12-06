// Package merge computes a session's effective tool set. It is an internal
// package of toolsurface: only toolsurface may import it, so no other package
// can assemble a provider tool list.
package merge

import (
	"strings"

	"github.com/johnewart/pyxis/coretools"
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// Policy decides what an unlisted server-wide tool means for a session.
//
// A purely subtractive model cannot express an allowlist: with
// InheritServerWide, a tool registered server-wide AFTERWARDS is silently
// gained by every session written before it. ProfileOnly makes silence mean
// no, so a tool registered later cannot leak into an existing session.
type Policy int

const (
	// InheritServerWide: every server-wide tool is visible unless disabled.
	InheritServerWide Policy = iota
	// ProfileOnly: the session sees ONLY core tools and the tools it
	// registered itself (where a profile's enabled mappings land).
	ProfileOnly
)

// PolicyProfileOnlyName is the persisted spelling of ProfileOnly (see
// store.SessionRow.ToolPolicy). InheritServerWide persists as "" so a row
// written before the column existed reads back as today's behaviour.
const PolicyProfileOnlyName = "profile_only"

// ParsePolicy maps a persisted/transport string to a Policy. Anything other
// than PolicyProfileOnlyName, including "", is InheritServerWide, so an
// unrecognised value fails OPEN to today's behaviour.
func ParsePolicy(s string) Policy {
	if strings.TrimSpace(s) == PolicyProfileOnlyName {
		return ProfileOnly
	}
	return InheritServerWide
}

// String returns the persisted spelling; InheritServerWide is "".
func (p Policy) String() string {
	if p == ProfileOnly {
		return PolicyProfileOnlyName
	}
	return ""
}

// Origin records WHY a tool is in a session's effective set.
type Origin string

const (
	// OriginCore: provided by llmd itself (coretools).
	OriginCore Origin = "core"
	// OriginSession: registered by/for this session.
	OriginSession Origin = "session-registered"
	// OriginServerWide: inherited from the server-wide registry.
	OriginServerWide Origin = "server-wide"
)

// Request is the full input to one effective-set computation. Its fields are
// unexported: build one with NewRequest.
type Request struct {
	serverWide []*llmv1.ToolDefinition
	session    []*llmv1.ToolDefinition
	disabled   map[string]struct{}
	policy     Policy
}

// NewRequest builds a Request. serverWide is the process-wide registry
// snapshot (plus tenant executor tools), session is what the session
// registered, disabled are its exclusions by trimmed name (deny wins), and
// policy decides the fate of tools present only in serverWide.
func NewRequest(serverWide, session []*llmv1.ToolDefinition, disabled map[string]struct{}, policy Policy) Request {
	return Request{serverWide: serverWide, session: session, disabled: disabled, policy: policy}
}

// WithoutDisabled returns the request with no disabled-tool exclusions.
func (r Request) WithoutDisabled() Request {
	r.disabled = nil
	return r
}

// Entry is one tool of the effective set plus its provenance.
type Entry struct {
	Def    *llmv1.ToolDefinition
	Origin Origin
}

// Name is the entry's trimmed tool name.
func (e Entry) Name() string { return strings.TrimSpace(e.Def.GetName()) }

// Effective computes the session's effective tool set:
//
//	effective = (core ∪ session-registered ∪ server-wide?) − disabled
//
// where server-wide is included only under InheritServerWide, and `− disabled`
// is applied last so deny wins. Guaranteed core tools (coretools.IsGuaranteed)
// survive the disabled list; ask_user can be disabled.
//
// Output is the name-sorted order of MergeDefinitions. Definitions are clones.
func Effective(req Request) []Entry {
	merged := MergeDefinitions(req.serverWide, req.session)
	fromSession := trimmedNameSet(req.session)
	out := make([]Entry, 0, len(merged))
	for _, d := range merged {
		name := strings.TrimSpace(d.GetName())
		isCore := d.GetProtected()
		_, registered := fromSession[name]

		// Deny last and absolute.
		if _, off := req.disabled[name]; off && !coretools.IsGuaranteed(name) {
			continue
		}
		// Silence means no (core tools are on by default).
		if !isCore && req.policy == ProfileOnly && !registered {
			continue
		}

		origin := OriginServerWide
		switch {
		case isCore:
			origin = OriginCore
		case registered:
			origin = OriginSession
		}
		out = append(out, Entry{Def: d, Origin: origin})
	}
	return out
}

// EffectiveDefinitions is Effective reduced to the definitions.
func EffectiveDefinitions(req Request) []*llmv1.ToolDefinition {
	entries := Effective(req)
	out := make([]*llmv1.ToolDefinition, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Def)
	}
	return out
}

// Allows reports whether name is in the effective set.
func Allows(req Request, name string) bool {
	want := strings.TrimSpace(name)
	if want == "" {
		return false
	}
	for _, e := range Effective(req) {
		if e.Name() == want {
			return true
		}
	}
	return false
}

// trimmedNameSet indexes defs by trimmed, non-empty name.
func trimmedNameSet(defs []*llmv1.ToolDefinition) map[string]struct{} {
	out := make(map[string]struct{}, len(defs))
	for _, d := range defs {
		if d == nil {
			continue
		}
		n := strings.TrimSpace(d.GetName())
		if n == "" {
			continue
		}
		out[n] = struct{}{}
	}
	return out
}
