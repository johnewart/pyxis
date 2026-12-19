# Declaring tool arguments

Two paths, depending on where the tool runs:

- **In-process Go tools** declare their arguments as a Go struct. Pyxis
  generates the JSON Schema the model sees, checks every call against it before
  your code runs, and hands your handler the decoded, typed struct. There is no
  proto file and no build step.
- **Remote and MCP tools** register with a JSON Schema string
  (`ToolDefinition.parameters_schema_json`).

## Go structs

```go
type NarfThingArgs struct {
	Target   string   `json:"target" tool:"required" desc:"What to narf."`
	Strength string   `json:"strength,omitempty" desc:"How hard." enum:"gentle,firm"`
	Tags     []string `json:"tags,omitempty"`
}

func registerNarf(svc *Service) llmdtools.RegisterFunc {
	return func(reg *toolregistry.Registry, handlers *toolseam.Handlers) error {
		return llmdtools.Register(reg, handlers, &llmv1.ToolDefinition{
			Name:           "narf_thing",
			Description:    "Narf a thing. Returns {narfed: true}.",
			Classification: llmv1.ToolClassification_TOOL_CLASSIFICATION_MUTATION,
		}, func(ctx context.Context, in NarfThingArgs, inv toolseam.Invocation) (toolseam.Result, error) {
			if err := svc.Narf(ctx, in.Target, in.Strength, in.Tags); err != nil {
				return toolseam.Result{}, err
			}
			return toolseam.Result{Content: `{"narfed":true}`}, nil
		})
	}
}
```

Pass the `RegisterFunc` in `llmdhost.Config.Tools`. Leave
`ParametersSchemaJson` unset on the definition: `Register` fills it from the
struct type and refuses a definition that sets it.

One struct per tool, one tool per action. Flat, specific arguments work far
better with small models than one tool whose action is chosen by a string field.

### What the model sees

- Property names come from the `json` tag (snake_case).
- A field is required only when tagged `tool:"required"`; `omitempty` does not
  decide it.
- `desc:"..."` sets the description; `enum:"a,b"` sets the allowed values.
- No properties other than the struct's fields are accepted.
- `map[string]any` is any JSON object; nested structs and slices are supported.
- Recursive types are refused at registration.

A call that does not match is answered with an invalid-arguments error naming
each problem, and your handler is not called. Unknown fields are rejected when
decoding.

## Remote and MCP tools

A tool registered over gRPC (an executor, a TypeScript client) or provided by an
MCP server sends its schema as a JSON Schema string in
`ToolDefinition.parameters_schema_json`. It must be an object schema that
compiles (`toolschema.CheckObjectSchema`); a bad schema string is refused at
registration. A stored definition written by an older version, which carries
the now-reserved field 20, still loads normally and keeps its
`parameters_schema_json`.

## Results

Decision: tool results and structured outputs stay on proto. They are declared
as proto messages through `resultspec`. Only arguments moved to structs and
JSON Schema.
