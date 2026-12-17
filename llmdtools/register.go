package llmdtools

import (
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolregistry"
	"github.com/johnewart/pyxis/toolseam"
	"google.golang.org/protobuf/proto"
)

// Register installs an in-process tool whose arguments are the struct T: it
// generates def's parameters schema from T, registers def into reg and a
// handler into handlers that validates each call, decodes the arguments into
// T and calls fn (see toolseam.TypedHandler).
//
// def carries everything else about the tool (name, description,
// classification, terminal kind, ...) and must NOT set
// parameters_schema_json: T is the schema. A def with no execution binding is
// registered as an inline builtin. def is not modified.
//
//	type NarfInput struct {
//	    Target string `json:"target" jsonschema_description:"What to narf."`
//	}
//	err := llmdtools.Register(reg, h, &llmv1.ToolDefinition{Name: "narf", Description: "Narf a thing."},
//	    func(ctx context.Context, in NarfInput, inv toolseam.Invocation) (toolseam.Result, error) { ... })
//
// Tools that only have a schema string (MCP servers, remote executors,
// session-registered tools) keep registering through toolregistry and
// toolseam.Handlers directly.
func Register[T any](reg *toolregistry.Registry, handlers *toolseam.Handlers, def *llmv1.ToolDefinition, fn toolseam.TypedFunc[T]) error {
	definition, h, err := Typed(def, fn)
	if err != nil {
		return err
	}
	if reg == nil || handlers == nil {
		return fmt.Errorf("register %s: registry and handler set are required", definition.GetName())
	}
	if err := reg.Register(definition); err != nil {
		return fmt.Errorf("register %s definition: %w", definition.GetName(), err)
	}
	if err := handlers.Register(definition.GetName(), h); err != nil {
		return fmt.Errorf("register %s handler: %w", definition.GetName(), err)
	}
	return nil
}

// Typed returns a copy of def with its parameters schema generated from T, and
// the matching handler, for callers that register through another path (llmd's
// own built-ins use Registry.RegisterBuiltin). Register is the usual entry
// point.
func Typed[T any](def *llmv1.ToolDefinition, fn toolseam.TypedFunc[T]) (*llmv1.ToolDefinition, toolseam.Handler, error) {
	if def == nil || strings.TrimSpace(def.GetName()) == "" {
		return nil, nil, fmt.Errorf("tool definition with a name is required")
	}
	if strings.TrimSpace(def.GetParametersSchemaJson()) != "" {
		return nil, nil, fmt.Errorf("tool %s: parameters_schema_json is generated from the argument type; leave it empty", def.GetName())
	}
	schema, h, err := toolseam.TypedHandler(fn)
	if err != nil {
		return nil, nil, fmt.Errorf("tool %s: %w", def.GetName(), err)
	}
	out := proto.Clone(def).(*llmv1.ToolDefinition)
	out.ParametersSchemaJson = schema
	if out.Execution == nil {
		out.Execution = &llmv1.ToolDefinition_InlineBuiltin{InlineBuiltin: &llmv1.ToolExecutionInlineBuiltin{}}
	}
	return out, h, nil
}
