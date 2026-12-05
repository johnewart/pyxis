// Package resultspec builds llmv1.ResultSpec values from proto message
// descriptors and decodes a TurnResult back into a proto message.
package resultspec

import (
	"encoding/json"
	"errors"
	"fmt"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ResultError is returned by DecodeResult when the turn ended with a typed
// failure instead of a result.
type ResultError struct {
	// Failure is the failure kind reported by the server.
	Failure llmv1.TurnResultFailure
	// Errors are the last validation errors, if any.
	Errors []string
}

// Error implements error.
func (e *ResultError) Error() string {
	s := "turn result failed: " + e.Failure.String()
	if len(e.Errors) > 0 {
		s += fmt.Sprintf(" (%d validation errors, first: %s)", len(e.Errors), e.Errors[0])
	}
	return s
}

// ResultSpecFor returns a ResultSpec whose JSON Schema describes msg's type.
// The spec name is the message's short name. maxCorrections 0 uses the server
// default.
func ResultSpecFor(msg proto.Message, maxCorrections int32) (*llmv1.ResultSpec, error) {
	if msg == nil {
		return nil, errors.New("resultspec: nil message")
	}
	md := msg.ProtoReflect().Descriptor()
	schema, err := SchemaFor(md)
	if err != nil {
		return nil, err
	}
	return &llmv1.ResultSpec{
		JsonSchema:     schema,
		Name:           string(md.Name()),
		MaxCorrections: maxCorrections,
	}, nil
}

// SchemaFor returns the JSON Schema (as a JSON string) for a message
// descriptor, matching protojson's encoding: JSON field names, enums as
// names, 64-bit integers as numbers or strings, maps as objects.
func SchemaFor(md protoreflect.MessageDescriptor) (string, error) {
	node, err := messageSchema(md, map[protoreflect.FullName]bool{})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(node)
	if err != nil {
		return "", fmt.Errorf("resultspec: marshal schema: %w", err)
	}
	return string(b), nil
}

func messageSchema(md protoreflect.MessageDescriptor, stack map[protoreflect.FullName]bool) (map[string]any, error) {
	switch md.FullName() {
	case "google.protobuf.Timestamp", "google.protobuf.Duration", "google.protobuf.FieldMask":
		return map[string]any{"type": "string"}, nil
	case "google.protobuf.Struct":
		return map[string]any{"type": "object"}, nil
	case "google.protobuf.Value", "google.protobuf.Any":
		return map[string]any{}, nil
	}
	if stack[md.FullName()] {
		return nil, fmt.Errorf("resultspec: recursive message %s is not supported", md.FullName())
	}
	stack[md.FullName()] = true
	defer delete(stack, md.FullName())

	props := map[string]any{}
	required := []string{}
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		s, err := fieldSchema(fd, stack)
		if err != nil {
			return nil, err
		}
		props[fd.JSONName()] = s
		// recovered_from_text is set by the server, never written by a model.
		if !fd.HasPresence() && !fd.IsList() && !fd.IsMap() && fd.FullName() != "llm.v1.TurnResult.recovered_from_text" {
			required = append(required, fd.JSONName())
		}
	}
	out := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out, nil
}

func fieldSchema(fd protoreflect.FieldDescriptor, stack map[protoreflect.FullName]bool) (map[string]any, error) {
	if fd.IsMap() {
		v, err := singularSchema(fd.MapValue(), stack)
		if err != nil {
			return nil, err
		}
		return map[string]any{"type": "object", "additionalProperties": v}, nil
	}
	s, err := singularSchema(fd, stack)
	if err != nil {
		return nil, err
	}
	if fd.IsList() {
		return map[string]any{"type": "array", "items": s}, nil
	}
	return s, nil
}

func singularSchema(fd protoreflect.FieldDescriptor, stack map[protoreflect.FullName]bool) (map[string]any, error) {
	switch fd.Kind() {
	case protoreflect.BoolKind:
		return map[string]any{"type": "boolean"}, nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind,
		protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return map[string]any{"type": "integer"}, nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind,
		protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return map[string]any{"type": []string{"integer", "string"}}, nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return map[string]any{"type": []string{"number", "string"}}, nil
	case protoreflect.StringKind, protoreflect.BytesKind:
		return map[string]any{"type": "string"}, nil
	case protoreflect.EnumKind:
		vals := fd.Enum().Values()
		names := make([]string, 0, vals.Len())
		for i := 0; i < vals.Len(); i++ {
			names = append(names, string(vals.Get(i).Name()))
		}
		return map[string]any{"type": "string", "enum": names}, nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageSchema(fd.Message(), stack)
	}
	return nil, fmt.Errorf("resultspec: unsupported field kind %s for %s", fd.Kind(), fd.FullName())
}

// DecodeResult unmarshals the JSON of a successful TurnResult into out using
// protojson. A failure result (or nil result) returns a *ResultError.
func DecodeResult(tr *llmv1.TurnResult, out proto.Message) error {
	if tr == nil {
		return &ResultError{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_UNSPECIFIED}
	}
	if _, ok := tr.GetOutcome().(*llmv1.TurnResult_Json); !ok {
		return &ResultError{Failure: tr.GetFailure(), Errors: tr.GetLastErrors().GetErrors()}
	}
	if err := protojson.Unmarshal([]byte(tr.GetJson()), out); err != nil {
		return fmt.Errorf("resultspec: decode result: %w", err)
	}
	return nil
}
