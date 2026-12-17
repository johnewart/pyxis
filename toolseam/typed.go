package toolseam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/johnewart/pyxis/toolschema"
)

// TypedFunc is a tool handler that receives its arguments decoded into T.
type TypedFunc[T any] func(ctx context.Context, args T, inv Invocation) (Result, error)

// ErrInvalidArguments marks a call whose arguments did not match the tool's
// schema; the handler did not run. Test with errors.Is.
var ErrInvalidArguments = errors.New("invalid arguments")

// TypedHandler builds a Handler whose arguments are declared by the struct T
// instead of a hand-written schema string. It returns T's JSON Schema (from
// toolschema.For; put it in the ToolDefinition) and a Handler that validates
// each call against that schema, decodes the arguments into T, and only then
// calls fn. A call that fails validation never reaches fn: the Handler returns
// an error wrapping ErrInvalidArguments that names every violation, so the
// model can correct the call.
//
// Most registrars should use llmdtools.Register, which also puts the schema in
// the definition and registers both halves.
func TypedHandler[T any](fn TypedFunc[T]) (schemaJSON string, h Handler, err error) {
	if fn == nil {
		return "", nil, fmt.Errorf("handler is nil")
	}
	schemaJSON, err = toolschema.For[T]()
	if err != nil {
		return "", nil, err
	}
	schema, err := toolschema.Compile(schemaJSON)
	if err != nil {
		return "", nil, err
	}
	h = func(ctx context.Context, raw json.RawMessage, inv Invocation) (Result, error) {
		doc := bytes.TrimSpace(raw)
		if len(doc) == 0 || bytes.Equal(doc, []byte("null")) {
			doc = []byte("{}")
		}
		if errs := schema.Validate(doc); len(errs) > 0 {
			return Result{}, fmt.Errorf("%w: %s", ErrInvalidArguments, strings.Join(errs, "; "))
		}
		var args T
		dec := json.NewDecoder(bytes.NewReader(doc))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrInvalidArguments, err)
		}
		return fn(ctx, args, inv)
	}
	return schemaJSON, h, nil
}
