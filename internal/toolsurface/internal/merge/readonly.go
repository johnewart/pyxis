package merge

import (
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// IsMutationTool reports whether def may mutate WORKSPACE state.
// Unspecified classification is treated as mutation (safe default).
//
// llmd's own core session tools are never workspace mutations, whatever their
// classification says: add_todo / update_todo / set_status / set_session_title
// write session bookkeeping rows, not anything a read-only agent is kept away
// from. This predicate (not FilterForReadOnly) holds the exemption because it
// also gates dispatch-time enforcement.
func IsMutationTool(def *llmv1.ToolDefinition) bool {
	if def == nil {
		return true
	}
	if def.GetProtected() {
		return false
	}
	switch def.GetClassification() {
	case llmv1.ToolClassification_TOOL_CLASSIFICATION_QUERY:
		return false
	case llmv1.ToolClassification_TOOL_CLASSIFICATION_MUTATION:
		return true
	default:
		return true
	}
}

// FilterDeclaredReadOnly keeps only tools declared read_only=true. Undeclared
// tools (including core tools) are dropped.
func FilterDeclaredReadOnly(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if d != nil && d.GetReadOnly() {
			out = append(out, d)
		}
	}
	return out
}

// FilterForReadOnly returns only query-classified tools from defs.
func FilterForReadOnly(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	if len(defs) == 0 {
		return nil
	}
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		if d == nil {
			continue
		}
		if !IsMutationTool(d) {
			out = append(out, d)
		}
	}
	return out
}
