// Package toolschema generates, compiles and validates the JSON Schema of tool
// arguments.
//
// Every tool's arguments are described to providers and MCP clients as a JSON
// Schema string (ToolDefinition.parameters_schema_json). Tools written in Go
// should not write that string by hand: they declare a struct and get the
// schema from For, and toolseam.TypedHandler decodes the arguments into the
// same struct, so the schema and the handler cannot disagree. Tools from
// outside (MCP servers, remote and session-registered tools) still supply a
// string; Compile and Validate treat both the same way.
package toolschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	gen "github.com/invopop/jsonschema"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// For returns the JSON Schema for tool arguments of type T, which must be a
// struct. The schema follows the struct's json tags:
//
//   - a field is required unless its json tag has omitempty;
//   - fields not in the struct are not allowed (additionalProperties false);
//   - `jsonschema_description:"..."` sets a field's description;
//   - `jsonschema:"enum=a,enum=b"` restricts a string to those values
//     (see github.com/invopop/jsonschema for the other keywords).
//
// The schema is inlined (no $ref or $defs) and carries no $schema or $id, so
// every provider accepts it.
func For[T any]() (string, error) {
	t := reflect.TypeOf((*T)(nil)).Elem()
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return "", fmt.Errorf("tool arguments must be a struct, got %s", t)
	}
	r := &gen.Reflector{
		Anonymous:      true,
		DoNotReference: true,
		ExpandedStruct: true,
	}
	s := r.ReflectFromType(t)
	s.Version = ""
	b, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("encode schema for %s: %w", t, err)
	}
	if _, err := Compile(string(b)); err != nil {
		return "", fmt.Errorf("schema generated for %s does not compile: %w", t, err)
	}
	return string(b), nil
}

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
