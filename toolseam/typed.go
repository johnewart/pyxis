package toolseam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolschema"
	"google.golang.org/protobuf/proto"
)

// TypedFunc is a tool handler that receives its arguments decoded into the
// proto message M (a generated message pointer type, e.g. *llmv1.AddTodoArgs).
type TypedFunc[M proto.Message] func(ctx context.Context, args M, inv Invocation) (Result, error)

// ErrInvalidArguments marks a call whose arguments did not match the tool's
// schema; the handler did not run. Test with errors.Is.
var ErrInvalidArguments = errors.New("invalid arguments")

// TypedHandler builds a Handler whose arguments are the proto message M. It
// returns M as a ToolArgumentsMessage (put it in the ToolDefinition: the
// registry generates the schema from it) and a Handler that checks each call
// against that schema, decodes it into a new M (toolschema.Unmarshal) and only
// then calls fn. A call that fails never reaches fn: the Handler returns an
// error wrapping ErrInvalidArguments that names every violation, so the model
// can correct the call.
//
// Most registrars should use llmdtools.Register, which also fills in the
// definition and registers both halves.
func TypedHandler[M proto.Message](fn TypedFunc[M]) (*llmv1.ToolArgumentsMessage, Handler, error) {
	if fn == nil {
		return nil, nil, fmt.Errorf("handler is nil")
	}
	var zero M
	am, err := toolschema.ArgumentsMessageFor(zero)
	if err != nil {
		return nil, nil, err
	}
	schemaJSON, err := toolschema.ForMessage(zero.ProtoReflect().Descriptor())
	if err != nil {
		return nil, nil, err
	}
	schema, err := toolschema.Compile(schemaJSON)
	if err != nil {
		return nil, nil, err
	}
	h := func(ctx context.Context, raw json.RawMessage, inv Invocation) (Result, error) {
		doc := bytes.TrimSpace(raw)
		if len(doc) == 0 || bytes.Equal(doc, []byte("null")) {
			doc = []byte("{}")
		}
		if errs := schema.Validate(doc); len(errs) > 0 {
			return Result{}, fmt.Errorf("%w: %s", ErrInvalidArguments, strings.Join(errs, "; "))
		}
		args := zero.ProtoReflect().New().Interface().(M)
		if err := toolschema.Unmarshal(doc, args); err != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrInvalidArguments, err)
		}
		return fn(ctx, args, inv)
	}
	return am, h, nil
}
