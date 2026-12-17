// Package toolschema is pyxis's one place for the JSON Schemas of tool
// arguments and structured results.
//
// Generating: a schema is generated from a proto message (ForMessage), which
// is the only generator. Tool arguments are declared as proto messages
// (ToolDefinition.arguments_message, or a Go message type in-process via
// llmdtools.Register) and results as proto messages (resultspec). The
// options in llmv1/tool_args.proto say what the model is told. MCP tools are
// the only ones whose schema arrives as a JSON Schema string.
//
// Checking: every schema pyxis accepts goes through CheckObjectSchema, and
// documents are checked against a compiled Schema with Validate.
//
// Decoding: Unmarshal turns JSON a model produced into the message, mapping
// the short enum values the model was shown back to enum names.
package toolschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// CheckObjectSchema is THE check for every JSON Schema pyxis accepts that
// describes a JSON object: tool parameters (from any source: in-process, API,
// session, executor, MCP), structured-output response formats, turn and
// pipeline-step result specs, and pipeline-step input schemas. There is no
// other schema check; callers that need one use this.
//
// An empty string passes (callers that require a schema check for empty
// themselves; for tool parameters it means "no declared arguments"). Anything
// else must be a JSON object that compiles as a JSON Schema, and if it
// declares a type, that type must be "object". A schema that fails this is
// refused where it enters, not when it is first used.
func CheckObjectSchema(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var top map[string]any
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return fmt.Errorf("schema must be a JSON object: %w", err)
	}
	if t, ok := top["type"]; ok && t != "object" {
		return fmt.Errorf("schema type must be \"object\", got %v", t)
	}
	if _, err := Compile(raw); err != nil {
		return fmt.Errorf("schema does not compile: %w", err)
	}
	return nil
}

// Schema is a compiled JSON Schema.
type Schema struct {
	s *jsonschema.Schema
}

// Compile parses and compiles a JSON Schema document.
func Compile(raw string) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("schema is not valid JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		return nil, err
	}
	s, err := c.Compile("schema.json")
	if err != nil {
		return nil, err
	}
	return &Schema{s: s}, nil
}

// Validate checks a JSON document against the schema and returns one message
// per violation, each naming where it is ("at /status: ..."). An empty list
// means the document is valid.
func (s *Schema) Validate(document []byte) []string {
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(string(document)))
	if err != nil {
		return []string{"not valid JSON: " + err.Error()}
	}
	verr := s.s.Validate(inst)
	if verr == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(verr, &ve) {
		return []string{verr.Error()}
	}
	var out []string
	var walk func(u *jsonschema.OutputUnit)
	walk = func(u *jsonschema.OutputUnit) {
		if len(u.Errors) == 0 && u.Error != nil {
			loc := u.InstanceLocation
			if loc == "" {
				loc = "/"
			}
			out = append(out, fmt.Sprintf("at %s: %s", loc, u.Error.String()))
		}
		for k := range u.Errors {
			walk(&u.Errors[k])
		}
	}
	walk(ve.DetailedOutput())
	if len(out) == 0 {
		out = []string{verr.Error()}
	}
	return out
}
