package mcpproxy

import (
	"strings"
	"testing"
)

// An MCP server whose tool schema does not compile is refused, naming the
// tool; a tool with no schema gets the open default.
func TestRegisterToolsChecksInputSchemas(t *testing.T) {
	r := &Registry{}
	tools, err := r.registerTools("srv", ServerConfig{}, []UpstreamTool{{Name: "no_schema"}})
	if err != nil {
		t.Fatalf("missing schema must be allowed: %v", err)
	}
	if len(tools) != 1 || tools[0].InputSchema["type"] != "object" {
		t.Fatalf("want the open default schema, got %+v", tools)
	}
	_, err = r.registerTools("srv", ServerConfig{}, []UpstreamTool{
		{Name: "fine", InputSchema: map[string]any{"type": "object"}},
		{Name: "broken", InputSchema: map[string]any{"type": "object", "required": "x"}},
	})
	if err == nil || !strings.Contains(err.Error(), `"broken"`) {
		t.Fatalf("want an error naming the broken tool, got %v", err)
	}
}
