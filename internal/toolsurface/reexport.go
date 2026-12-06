package toolsurface

import (
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface/internal/merge"
)

// Re-exports for packages that need tool policy parsing and classification
// but never assemble a tool list. Nothing here builds, merges or filters a
// tool list: assembly lives only behind Surface.

// Policy decides what an unlisted server-wide tool means for a session.
type Policy = merge.Policy

const (
	// InheritServerWide: every server-wide tool is visible unless disabled.
	InheritServerWide = merge.InheritServerWide
	// ProfileOnly: only core tools and session-registered tools are visible.
	ProfileOnly = merge.ProfileOnly
)

// PolicyProfileOnlyName is the persisted spelling of ProfileOnly.
const PolicyProfileOnlyName = merge.PolicyProfileOnlyName

// ParsePolicy maps a persisted/transport string to a Policy.
func ParsePolicy(s string) Policy { return merge.ParsePolicy(s) }

// IsMutationTool reports whether def may mutate workspace state.
func IsMutationTool(def *llmv1.ToolDefinition) bool { return merge.IsMutationTool(def) }

// RedactSecretsForList returns clones with bearer token and HMAC secret removed.
func RedactSecretsForList(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	return merge.RedactSecretsForList(defs)
}

func stripForProvider(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	return merge.StripForProvider(defs)
}

// Origin records why a tool is in a session's effective set.
type Origin = merge.Origin

// Entry is one effective tool plus its origin.
type Entry = merge.Entry
