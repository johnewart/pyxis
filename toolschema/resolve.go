package toolschema

import (
	"errors"
	"fmt"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
)

// Resolve returns def ready to register: its parameters_schema_json must be a
// JSON object schema (CheckObjectSchema); a bad schema is refused. Go tools
// get the schema from a struct (ForStruct) before they reach here; remote and
// MCP tools send it as a string. def is not modified.
func Resolve(def *llmv1.ToolDefinition) (*llmv1.ToolDefinition, error) {
	if def == nil {
		return nil, errors.New("tool definition is nil")
	}
	if err := CheckObjectSchema(def.GetParametersSchemaJson()); err != nil {
		return nil, fmt.Errorf("parameters %w", err)
	}
	return proto.Clone(def).(*llmv1.ToolDefinition), nil
}
