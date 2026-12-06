package toolsurface

import (
	"fmt"
	"sort"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
)

// ToolSet is the opaque set of tools a provider is offered or a surface lists.
// It has unexported fields and no exported constructor or append: only this
// package can produce one, and readers can only inspect it.
type ToolSet struct {
	defs []*llmv1.ToolDefinition
}

// newToolSet clones defs (secrets already redacted by the caller) into a set,
// dropping nil and unnamed entries. Every ToolSet is built here, so this is
// where names are guaranteed unique: provider APIs reject two tools with one
// name. Precedence between sources is decided upstream (merge.MergeDefinitions,
// Surface.effective); a duplicate reaching this point means some path skipped
// that, which is a bug: newToolSet panics.
// Registration rejects takeovers of protected tools, so a duplicate cannot
// arise from valid input.
func newToolSet(defs []*llmv1.ToolDefinition) ToolSet {
	seen := make(map[string]struct{}, len(defs))
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, d := range defs {
		name := strings.TrimSpace(d.GetName())
		if d == nil || name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			panic(fmt.Sprintf("toolsurface: duplicate tool name %q in assembled set", name))
		}
		seen[name] = struct{}{}
		out = append(out, proto.Clone(d).(*llmv1.ToolDefinition))
	}
	return ToolSet{defs: out}
}

// Definitions returns clones of the set's tool definitions (secrets redacted),
// so a caller cannot change the set through them.
func (t ToolSet) Definitions() []*llmv1.ToolDefinition {
	out := make([]*llmv1.ToolDefinition, len(t.defs))
	for i, d := range t.defs {
		out[i] = proto.Clone(d).(*llmv1.ToolDefinition)
	}
	return out
}

// ProviderDefinitions returns clones reduced to the model-facing fields (name,
// description, JSON schema, classification): what a provider SDK may receive.
func (t ToolSet) ProviderDefinitions() []*llmv1.ToolDefinition {
	return stripForProvider(t.defs)
}

// Names returns the tool names in set order.
func (t ToolSet) Names() []string {
	out := make([]string, len(t.defs))
	for i, d := range t.defs {
		out[i] = strings.TrimSpace(d.GetName())
	}
	return out
}

// Has reports whether the set contains a tool with this (trimmed) name.
func (t ToolSet) Has(name string) bool {
	want := strings.TrimSpace(name)
	for _, d := range t.defs {
		if strings.TrimSpace(d.GetName()) == want {
			return want != ""
		}
	}
	return false
}

// Len is the number of tools in the set.
func (t ToolSet) Len() int { return len(t.defs) }

func sortedNames(defs []*llmv1.ToolDefinition) []string {
	out := make([]string, 0, len(defs))
	for _, d := range defs {
		out = append(out, strings.TrimSpace(d.GetName()))
	}
	sort.Strings(out)
	return out
}
