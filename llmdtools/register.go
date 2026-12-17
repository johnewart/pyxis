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

// Register installs an in-process tool whose arguments are the proto message
// M: def gets M as its arguments_message (the registry generates the JSON
// Schema from it, exactly as for a remote tool that sends a descriptor), and
// handlers gets a handler that checks each call, decodes it into a new M and
// calls fn (see toolseam.TypedHandler).
//
// def carries everything else about the tool (name, description,
// classification, terminal kind, ...) and must not set
// parameters_schema_json or arguments_message. A def with no execution
// binding is registered as an inline builtin. def is not modified.
//
//	// notes.proto: message NarfArgs { string target = 1 [(llm.v1.field) = {description: "What to narf.", required: true}]; }
//	err := llmdtools.Register(reg, h, &llmv1.ToolDefinition{Name: "narf", Description: "Narf a thing."},
//	    func(ctx context.Context, in *notesv1.NarfArgs, inv toolseam.Invocation) (toolseam.Result, error) { ... })
func Register[M proto.Message](reg *toolregistry.Registry, handlers *toolseam.Handlers, def *llmv1.ToolDefinition, fn toolseam.TypedFunc[M]) error {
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

// Typed returns a copy of def declaring M as its arguments (with the schema
// generated, as the registry would), and the matching handler, for callers
// that register through another path (llmd's own built-ins use
// Registry.RegisterBuiltin). Register is the usual entry point.
func Typed[M proto.Message](def *llmv1.ToolDefinition, fn toolseam.TypedFunc[M]) (*llmv1.ToolDefinition, toolseam.Handler, error) {
	if def == nil || strings.TrimSpace(def.GetName()) == "" {
		return nil, nil, fmt.Errorf("tool definition with a name is required")
	}
	if strings.TrimSpace(def.GetParametersSchemaJson()) != "" || def.GetArgumentsMessage() != nil {
		return nil, nil, fmt.Errorf("tool %s: the arguments come from the message type; leave parameters_schema_json and arguments_message unset", def.GetName())
	}
	am, h, err := toolseam.TypedHandler(fn)
	if err != nil {
		return nil, nil, fmt.Errorf("tool %s: %w", def.GetName(), err)
	}
	out := proto.Clone(def).(*llmv1.ToolDefinition)
	out.ArgumentsMessage = am
	if out.Execution == nil {
		out.Execution = &llmv1.ToolDefinition_InlineBuiltin{InlineBuiltin: &llmv1.ToolExecutionInlineBuiltin{}}
	}
	resolved, err := toolschema.Resolve(out)
	if err != nil {
		return nil, nil, fmt.Errorf("tool %s: %w", def.GetName(), err)
	}
	return resolved, h, nil
}
