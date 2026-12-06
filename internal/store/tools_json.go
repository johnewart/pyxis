package store

import (
	"encoding/json"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/encoding/protojson"
)

// decodeLegacyToolsJSON decodes the retired llmd_sessions.tools_json value (a
// JSON array of protojson-encoded tool definitions). Only the tools_json data
// migration uses it; an undecodable entry is an error.
func decodeLegacyToolsJSON(s string) ([]*llmv1.ToolDefinition, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return nil, err
	}
	out := make([]*llmv1.ToolDefinition, 0, len(raw))
	for i, r := range raw {
		var td llmv1.ToolDefinition
		if err := protojson.Unmarshal(r, &td); err != nil {
			return nil, fmt.Errorf("tool %d: %w", i, err)
		}
		out = append(out, &td)
	}
	return out, nil
}
