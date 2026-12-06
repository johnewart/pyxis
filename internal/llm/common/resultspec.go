package common

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// SubmitResultToolName is the synthetic tool a turn with a ResultSpec uses to
// submit its typed result. It is handled in-process and never dispatched.
const SubmitResultToolName = "submit_result"

// DefaultMaxCorrections is used when ResultSpec.max_corrections is 0.
const DefaultMaxCorrections = 3

// NormalizeSchema is the schema normalization shared by PickResponseFormat and
// the result contract: trim, require valid JSON, default the name. ok is false
// when raw is empty or not valid JSON.
func NormalizeSchema(raw, name string) (schema json.RawMessage, schemaName string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !json.Valid([]byte(raw)) {
		return nil, "", false
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = DefaultSchemaName
	}
	return json.RawMessage(raw), name, true
}

// SubmitResultTool builds the submit_result tool definition for a spec. The
// input schema is the spec's JSON schema.
func SubmitResultTool(spec *llmv1.ResultSpec) (*llmv1.ToolDefinition, error) {
	schema, name, ok := NormalizeSchema(spec.GetJsonSchema(), spec.GetName())
	if !ok {
		return nil, errors.New("result_spec.json_schema is empty or not valid JSON")
	}
	if _, err := compileSchema(schema); err != nil {
		return nil, fmt.Errorf("result_spec.json_schema: %w", err)
	}
	return &llmv1.ToolDefinition{
		Name: SubmitResultToolName,
		Description: fmt.Sprintf("Submit the final %s result. Call this when you are done; the arguments must match the schema. "+
			"If validation errors come back, fix them and call it again.", name),
		ParametersSchemaJson: string(schema),
		Protected:            true,
		TerminalKind:         llmv1.TerminalKind_TERMINAL_KIND_ALWAYS,
	}, nil
}

// SubmitResultBuiltinOwner is the owner recorded for the submit_result built-in.
const SubmitResultBuiltinOwner = "llmd-turn"

// SubmitResultPlaceholder is the definition registered server-wide as a
// protected, turn-scoped built-in so no other tool can take the name. It has
// no execution binding (the turn handles calls in-process); the surface never
// offers it outside a turn with a ResultSpec.
func SubmitResultPlaceholder() *llmv1.ToolDefinition {
	return &llmv1.ToolDefinition{
		Name:                 SubmitResultToolName,
		Description:          "Submit the final typed result of a turn that requires one.",
		ParametersSchemaJson: `{"type":"object"}`,
		Protected:            true,
		TerminalKind:         llmv1.TerminalKind_TERMINAL_KIND_ALWAYS,
	}
}

// EffectiveMaxCorrections returns the correction budget for a spec.
func EffectiveMaxCorrections(spec *llmv1.ResultSpec) int {
	if n := int(spec.GetMaxCorrections()); n > 0 {
		return n
	}
	return DefaultMaxCorrections
}

func compileSchema(schema json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(schema)))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("result.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("result.json")
}

// ValidateAgainstSchema validates a JSON document against a JSON schema and
// returns one message per violation. An empty list means valid.
func ValidateAgainstSchema(schema json.RawMessage, document string) []string {
	sch, err := compileSchema(schema)
	if err != nil {
		return []string{"schema is not usable: " + err.Error()}
	}
	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(document))
	if err != nil {
		return []string{"arguments are not valid JSON: " + err.Error()}
	}
	verr := sch.Validate(inst)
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
