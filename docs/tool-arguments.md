# Declaring tool arguments as proto messages

A tool's arguments are a proto message. Pyxis turns the message into the JSON
Schema the model is shown, checks every call against it before your code runs,
and hands your handler the decoded, typed message. You never write JSON Schema.

This page is for programs that embed Pyxis in Go (`llmdhost`) and add their own
tools. Tools that bring their own JSON Schema (MCP servers) are covered at the end.

## What you need from Pyxis

| When | What |
|---|---|
| Compiling your `.proto` files | `llmv1/tool_args.proto`: the options that set what the model sees (descriptions, required fields, enum values) |
| Your generated Go code | imports `github.com/johnewart/pyxis/gen/llmv1`, where those options' Go types live |
| Run time | `llmdtools.Register`, `toolseam` (handler and result types) and `llmv1.ToolDefinition` |

You get `tool_args.proto` from the Pyxis module you already depend on, with the
`pyxis-protos` command. No registry, and no copy in your repository.

## Adopting it

### 1. Write the arguments message

```proto
syntax = "proto3";

package acme.v1;

import "llmv1/tool_args.proto";

option go_package = "example.com/acme/gen/acmev1;acmev1";

// narf_thing.
message NarfThingArgs {
  string target = 1 [(llm.v1.field) = {
    description: "What to narf."
    required: true
  }];
  NarfStrength strength = 2 [(llm.v1.field).description = "How hard."];
  repeated string tags = 3;
}

enum NarfStrength {
  NARF_STRENGTH_UNSPECIFIED = 0;
  NARF_STRENGTH_GENTLE = 1 [(llm.v1.value) = "gentle"];
  NARF_STRENGTH_FIRM = 2 [(llm.v1.value) = "firm"];
}
```

One message per tool, one tool per action. Flat, specific arguments work far
better with small models than one tool whose action is chosen by a string field.

### 2. Get `tool_args.proto` in your build

From your Go module (the directory with `go.mod`), before generating code:

```sh
go run github.com/johnewart/pyxis/cmd/pyxis-protos -out third_party/pyxis
```

- It writes `third_party/pyxis/llmv1/tool_args.proto` from the Pyxis version in
  your `go.mod`, following a `replace` directive if you have one, so it always
  matches the library you link.
- Do not commit `third_party/pyxis`: add it to `.gitignore` and run the command
  in your build (for example as the first step of `make gen`).
- `-list` prints the files it would write.

### 3. Compile against it

**protoc:** add the directory as an include path:

```sh
protoc -I proto -I third_party/pyxis --go_out=... proto/acme/v1/tool_args.proto
```

**buf:** list it as a second module in `buf.yaml`, and generate only your own
module so Pyxis's file is used for imports but never regenerated:

```yaml
# buf.yaml
version: v2
modules:
  - path: proto
  - path: third_party/pyxis
```

```yaml
# buf.gen.yaml
version: v2
inputs:
  - directory: proto
plugins:
  - local: protoc-gen-go
    out: gen
    opt: module=example.com/acme/gen
```

Your generated Go then imports `github.com/johnewart/pyxis/gen/llmv1`.

If the same buf setup also generates TypeScript for a frontend, keep the tool
argument files out of that generation (`exclude_paths` in `buf.gen.yaml`, plus a
second, Go-only template for them): their TypeScript would import Pyxis's `llmv1`
code, which the frontend does not have. Owlbert does this; see its `buf.gen.yaml`
and `buf.gen.tools.yaml`.

### 4. Register the tool

```go
func registerNarf(svc *Service) llmdtools.RegisterFunc {
	return func(reg *toolregistry.Registry, handlers *toolseam.Handlers) error {
		return llmdtools.Register(reg, handlers, &llmv1.ToolDefinition{
			Name:           "narf_thing",
			Description:    "Narf a thing. Returns {narfed: true}.",
			Classification: llmv1.ToolClassification_TOOL_CLASSIFICATION_MUTATION,
		}, func(ctx context.Context, in *acmev1.NarfThingArgs, inv toolseam.Invocation) (toolseam.Result, error) {
			// in is already checked against the schema: target is present,
			// strength is gentle or firm, and nothing else was sent.
			if err := svc.Narf(ctx, in.GetTarget(), in.GetStrength(), in.GetTags()); err != nil {
				return toolseam.Result{}, err
			}
			return toolseam.Result{Content: `{"narfed":true}`}, nil
		})
	}
}
```

Pass the `RegisterFunc` in `llmdhost.Config.Tools`. Leave `ParametersSchemaJson`
and `ArgumentsMessage` unset on the definition: `Register` fills them from the
message type, and refuses a definition that sets them.

## What the model sees

The message becomes a JSON Schema with these rules:

- Property names are the proto field names (`block_key`, not `blockKey`).
- A field is required only if it has `(llm.v1.field).required = true`. Proto3
  cannot tell a missing value from an empty one, so this is declared, not guessed.
- `(llm.v1.field).description` and `(llm.v1.message).description` become
  descriptions. Proto comments do not: generated Go code does not keep them.
- An enum offers its `(llm.v1.value)` strings (`"gentle"`, `"firm"`); values
  without one are not offered. An enum with no `(llm.v1.value)` at all offers
  its value names.
- No properties other than the message's fields are accepted.
- `repeated` is an array, `map` an object, a nested message a nested object.
  `google.protobuf.Struct` is any JSON object (use it only for data whose shape
  the user defines); `Timestamp`, `Duration` and `FieldMask` are strings; 64-bit
  integers accept a number or a string.
- Recursive messages are not supported: registration fails.

A call that does not match is answered with an invalid-arguments error that
names each problem (`at /strength: value must be one of 'gentle', 'firm'`), and
your handler is not called. Your handler only has to check what a schema cannot
express, such as whether a key exists.

## Tools in other languages and remote tools

A tool registered over gRPC (an executor, a TypeScript client) sends its
message's descriptor instead of a schema: `ToolDefinition.arguments_message`
carries the message name and a `FileDescriptorSet`. In TypeScript,
`protoTool({ name, description, arguments: NarfThingArgsSchema, execute })` from
`@pyxis-llm/client` does this and decodes the arguments for `execute`.
Those programs need `tool_args.proto` too; `pyxis-protos` needs Go, so for now a
TypeScript or Python program without Go has to obtain the file some other way.

## Tools with their own JSON Schema

MCP servers describe their tools with a JSON Schema, and Pyxis accepts that
schema as is (it must compile, or the tool is refused). A Go program can still
register a tool with `ToolDefinition.ParametersSchemaJson` and a raw
`toolseam.Handlers.Register` handler (`examples/embed` does), but you then
write the schema and parse the arguments yourself. Prefer a message.
