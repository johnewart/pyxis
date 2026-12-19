package toolschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// ForType returns the JSON Schema of the Go struct type T (see ForStruct).
func ForType[T any]() (string, error) {
	return ForStruct(reflect.TypeOf((*T)(nil)).Elem())
}

// ForStruct returns the JSON Schema (as a JSON string) of a Go struct type,
// in the same shape ForMessage emits:
//
//   - property names come from the json tag (snake_case); "-" skips a field;
//   - a field is required only when tagged tool:"required";
//   - desc:"..." is the description and enum:"a,b" the enum values;
//   - additionalProperties is false on every struct;
//   - map[string]any and any are free-form; nested structs, pointers and
//     slices are supported; 64-bit integers and floats also accept strings.
//
// A recursive type is an error.
func ForStruct(t reflect.Type) (string, error) {
	if t == nil {
		return "", errors.New("toolschema: nil type")
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return "", fmt.Errorf("toolschema: %s is not a struct", t)
	}
	node, err := typeSchema(t, map[reflect.Type]bool{})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(node)
	if err != nil {
		return "", fmt.Errorf("toolschema: marshal schema of %s: %w", t, err)
	}
	return string(b), nil
}

var (
	timeType     = reflect.TypeOf(time.Time{})
	durationType = reflect.TypeOf(time.Duration(0))
)

func typeSchema(t reflect.Type, stack map[reflect.Type]bool) (map[string]any, error) {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	switch t {
	case timeType, durationType:
		return map[string]any{"type": "string"}, nil
	}
	switch t.Kind() {
	case reflect.Bool:
		return map[string]any{"type": "boolean"}, nil
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Uint8, reflect.Uint16, reflect.Uint32:
		return map[string]any{"type": "integer"}, nil
	case reflect.Int, reflect.Int64, reflect.Uint, reflect.Uint64:
		return map[string]any{"type": []string{"integer", "string"}}, nil
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": []string{"number", "string"}}, nil
	case reflect.String:
		return map[string]any{"type": "string"}, nil
	case reflect.Interface:
		return map[string]any{}, nil
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string"}, nil
		}
		items, err := typeSchema(t.Elem(), stack)
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "array", "items": items}, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("toolschema: map key of %s must be a string", t)
		}
		if t.Elem().Kind() == reflect.Interface {
			return map[string]any{"type": "object"}, nil
		}
		v, err := typeSchema(t.Elem(), stack)
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "object", "additionalProperties": v}, nil
	case reflect.Struct:
		return structNode(t, stack)
	}
	return nil, fmt.Errorf("toolschema: unsupported type %s", t)
}

func structNode(t reflect.Type, stack map[reflect.Type]bool) (map[string]any, error) {
	if stack[t] {
		return nil, fmt.Errorf("toolschema: recursive type %s is not supported", t)
	}
	stack[t] = true
	defer delete(stack, t)

	props := map[string]any{}
	var required []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			return nil, fmt.Errorf("toolschema: field %s.%s needs a json tag", t, f.Name)
		}
		s, err := typeSchema(f.Type, stack)
		if err != nil {
			return nil, fmt.Errorf("field %s.%s: %w", t, f.Name, err)
		}
		if e := strings.TrimSpace(f.Tag.Get("enum")); e != "" {
			var vals []string
			for _, v := range strings.Split(e, ",") {
				vals = append(vals, strings.TrimSpace(v))
			}
			target := s
			if items, ok := s["items"].(map[string]any); ok {
				target = items
			}
			target["type"] = "string"
			target["enum"] = vals
		}
		if d := strings.TrimSpace(f.Tag.Get("desc")); d != "" {
			s["description"] = d
		}
		props[name] = s
		for _, opt := range strings.Split(f.Tag.Get("tool"), ",") {
			if strings.TrimSpace(opt) == "required" {
				required = append(required, name)
			}
		}
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	return out, nil
}
