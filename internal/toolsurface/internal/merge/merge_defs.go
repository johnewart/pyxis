package merge

import (
	"sort"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
)

// MergeDefinitions merges server-wide and per-agent tool definitions. Agent
// entries override server entries with the same name, EXCEPT when the
// server definition is protected (ToolDefinition.Protected: registered as a
// built-in, or declared non-replaceable): then the server definition wins.
//
// The result is sorted by tool name. Full protobuf is preserved.
func MergeDefinitions(server, agent []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	by := make(map[string]*llmv1.ToolDefinition)
	protectedServer := make(map[string]struct{})
	for _, t := range server {
		if t == nil {
			continue
		}
		n := strings.TrimSpace(t.GetName())
		if n == "" {
			continue
		}
		by[n] = proto.Clone(t).(*llmv1.ToolDefinition)
		by[n].Name = n
		if t.GetProtected() {
			protectedServer[n] = struct{}{}
		} else {
			delete(protectedServer, n)
		}
	}
	for _, t := range agent {
		if t == nil {
			continue
		}
		n := strings.TrimSpace(t.GetName())
		if n == "" {
			continue
		}
		if _, locked := protectedServer[n]; locked {
			continue
		}
		by[n] = proto.Clone(t).(*llmv1.ToolDefinition)
		by[n].Name = n
	}
	names := make([]string, 0, len(by))
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]*llmv1.ToolDefinition, 0, len(names))
	for _, n := range names {
		out = append(out, by[n])
	}
	return out
}

// MergeDefinitionsExcluding is the InheritServerWide special case of
// Effective: MergeDefinitions followed by the per-session exclusion. DENY
// WINS; guaranteed core tools are exempt (coretools.IsGuaranteed).
func MergeDefinitionsExcluding(server, agent []*llmv1.ToolDefinition, disabled map[string]struct{}) []*llmv1.ToolDefinition {
	return EffectiveDefinitions(NewRequest(server, agent, disabled, InheritServerWide))
}

// StripForProvider returns copies with only model-facing fields (name,
// description, JSON schema). Provider SDKs must not receive webhook URLs or
// secrets.
func StripForProvider(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	if len(defs) == 0 {
		return nil
	}
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, t := range defs {
		if t == nil {
			continue
		}
		out = append(out, &llmv1.ToolDefinition{
			Name:                 strings.TrimSpace(t.GetName()),
			Description:          t.GetDescription(),
			ParametersSchemaJson: t.GetParametersSchemaJson(),
			Classification:       t.GetClassification(),
			ReadOnly:             t.GetReadOnly(),
			TerminalKind:         t.GetTerminalKind(),
		})
	}
	return out
}

// RedactSecretsForList returns clones safe to return from ListTools (removes
// bearer token and HMAC secret).
func RedactSecretsForList(defs []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	if len(defs) == 0 {
		return nil
	}
	out := make([]*llmv1.ToolDefinition, 0, len(defs))
	for _, t := range defs {
		if t == nil {
			continue
		}
		cp := proto.Clone(t).(*llmv1.ToolDefinition)
		if wh := cp.GetHttpWebhook(); wh != nil {
			wh.BearerToken = nil
			wh.HmacSecret = nil
		}
		out = append(out, cp)
	}
	return out
}
