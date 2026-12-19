package toolseam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/johnewart/pyxis/toolschema"
	"google.golang.org/protobuf/proto"
)

// coerceNumericStrings rewrites quoted numbers ("8") at positions where t
// is a numeric Go type, because the generated schema allows them (as
// protojson does). Anything it cannot handle is returned unchanged and left
// to the decoder to report.
func coerceNumericStrings(doc []byte, t reflect.Type) []byte {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return doc
	}
	out, err := json.Marshal(coerceValue(v, t))
	if err != nil {
		return doc
	}
	return out
}

func coerceValue(v any, t reflect.Type) any {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch x := v.(type) {
	case string:
		switch t.Kind() {
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
			reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
			reflect.Float32, reflect.Float64:
			var n json.Number
			if json.Unmarshal([]byte(x), &n) == nil && n != "" {
				return n
			}
		}
	case []any:
		if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			for i := range x {
				x[i] = coerceValue(x[i], t.Elem())
			}
		}
	case map[string]any:
		switch t.Kind() {
		case reflect.Map:
			for k := range x {
				x[k] = coerceValue(x[k], t.Elem())
			}
		case reflect.Struct:
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				name := f.Name
				if tag := strings.Split(f.Tag.Get("json"), ",")[0]; tag == "-" {
					continue
				} else if tag != "" {
					name = tag
				}
				if fv, ok := x[name]; ok {
					x[name] = coerceValue(fv, f.Type)
				}
			}
		}
	}
	return v
}

// TypedFunc is a tool handler that receives its arguments decoded into T, a
// Go struct type (or a pointer to one).
type TypedFunc[T any] func(ctx context.Context, args T, inv Invocation) (Result, error)

// ErrInvalidArguments marks a call whose arguments did not match the tool's
// schema; the handler did not run. Test with errors.Is.
var ErrInvalidArguments = errors.New("invalid arguments")

var protoMessageType = reflect.TypeOf((*proto.Message)(nil)).Elem()

// TypedHandler builds a Handler whose arguments are the Go struct T. It
// returns the JSON Schema generated from T (toolschema.ForStruct; put it in
// the ToolDefinition's parameters_schema_json) and a Handler that checks each
// call against that schema, decodes it into a new T with unknown fields
// rejected, and only then calls fn. A call that fails never reaches fn: the
// Handler returns an error wrapping ErrInvalidArguments that names every
// problem, so the model can correct the call.
//
// T must not be a proto message: tool arguments are declared only as Go
// structs, and TypedHandler returns an error for a proto.Message type.
//
// Most registrars should use llmdtools.Register, which also fills in the
// definition and registers both halves.
func TypedHandler[T any](fn TypedFunc[T]) (string, Handler, error) {
	if fn == nil {
		return "", nil, fmt.Errorf("handler is nil")
	}
	typ := reflect.TypeOf((*T)(nil)).Elem()
	if typ.Implements(protoMessageType) || reflect.PointerTo(typ).Implements(protoMessageType) {
		return "", nil, fmt.Errorf("tool arguments must be a Go struct, not the proto message %s", typ)
	}
	schemaJSON, err := toolschema.ForType[T]()
	newArgs := func(doc []byte) (T, error) {
		var v T
		target := any(&v)
		if typ.Kind() == reflect.Ptr {
			v = reflect.New(typ.Elem()).Interface().(T)
			target = v
		}
		doc = coerceNumericStrings(doc, typ)
		dec := json.NewDecoder(bytes.NewReader(doc))
		dec.DisallowUnknownFields()
		if derr := dec.Decode(target); derr != nil {
			var z T
			return z, derr
		}
		return v, nil
	}
	if err != nil {
		return "", nil, err
	}
	schema, err := toolschema.Compile(schemaJSON)
	if err != nil {
		return "", nil, err
	}
	h := func(ctx context.Context, raw json.RawMessage, inv Invocation) (Result, error) {
		doc := bytes.TrimSpace(raw)
		if len(doc) == 0 || bytes.Equal(doc, []byte("null")) {
			doc = []byte("{}")
		}
		if errs := schema.Validate(doc); len(errs) > 0 {
			return Result{}, fmt.Errorf("%w: %s", ErrInvalidArguments, strings.Join(errs, "; "))
		}
		args, derr := newArgs(doc)
		if derr != nil {
			return Result{}, fmt.Errorf("%w: %v", ErrInvalidArguments, derr)
		}
		return fn(ctx, args, inv)
	}
	return schemaJSON, h, nil
}
