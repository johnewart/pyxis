package llmdtools

import (
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolregistry"
	"github.com/johnewart/pyxis/toolschema"
	"github.com/johnewart/pyxis/toolseam"
	"google.golang.org/protobuf/proto"
)

// Register installs an in-process tool whose arguments are the Go struct T:
// def gets the JSON Schema generated from T as its parameters_schema_json,
// and handlers gets a handler that checks each call against that schema,
// decodes it into a new T (unknown fields rejected) and calls fn (see
// toolseam.TypedHandler). An invalid call returns toolseam.ErrInvalidArguments
// naming the bad fields, and fn does not run.
//
// def carries everything else about the tool (name, description,
// classification, terminal kind, ...) and must not set
// parameters_schema_json. A def with no execution
// binding is registered as an inline builtin. def is not modified.
//
//	type NarfArgs struct {
//	    Target string `json:"target" tool:"required" desc:"What to narf."`
//	}
//	err := llmdtools.Register(reg, h, &llmv1.ToolDefinition{Name: "narf", Description: "Narf a thing."},
//	    func(ctx context.Context, in NarfArgs, inv toolseam.Invocation) (toolseam.Result, error) { ... })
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

// Typed returns a copy of def with the schema generated from T set as its
// parameters_schema_json, and the matching handler, for callers that register
// through another path (llmd's own built-ins use Registry.RegisterBuiltin).
// Register is the usual entry point.
func Typed[T any](def *llmv1.ToolDefinition, fn toolseam.TypedFunc[T]) (*llmv1.ToolDefinition, toolseam.Handler, error) {
	if def == nil || strings.TrimSpace(def.GetName()) == "" {
		return nil, nil, fmt.Errorf("tool definition with a name is required")
	}
	if strings.TrimSpace(def.GetParametersSchemaJson()) != "" {
		return nil, nil, fmt.Errorf("tool %s: the arguments come from the argument type; leave parameters_schema_json unset", def.GetName())
	}
	schemaJSON, h, err := toolseam.TypedHandler(fn)
	if err != nil {
		return nil, nil, fmt.Errorf("tool %s: %w", def.GetName(), err)
	}
	out := proto.Clone(def).(*llmv1.ToolDefinition)
	out.ParametersSchemaJson = schemaJSON
	if out.Execution == nil {
		out.Execution = &llmv1.ToolDefinition_InlineBuiltin{InlineBuiltin: &llmv1.ToolExecutionInlineBuiltin{}}
	}
	resolved, err := toolschema.Resolve(out)
	if err != nil {
		return nil, nil, fmt.Errorf("tool %s: %w", def.GetName(), err)
	}
	return resolved, h, nil
}
