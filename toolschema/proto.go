package toolschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// ForMessage returns the JSON Schema (as a JSON string) of a message, as
// models are shown it:
//
//   - property names are the proto field names (snake_case);
//   - (llm.v1.field).description and (llm.v1.message).description become
//     descriptions; (llm.v1.field).required lists a field as required;
//   - no properties other than the message's fields are allowed;
//   - an enum offers the (llm.v1.value) strings of its values, or, when no
//     value has one, the value names;
//   - 64-bit integers and floats accept numbers or strings, as protojson does;
//     maps are objects; google.protobuf.Struct is any object, Value any JSON;
//     Timestamp, Duration and FieldMask are strings.
//
// Recursive messages are not supported.
func ForMessage(md protoreflect.MessageDescriptor) (string, error) {
	if md == nil {
		return "", errors.New("toolschema: nil message descriptor")
	}
	node, err := messageSchema(md, map[protoreflect.FullName]bool{})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(node)
	if err != nil {
		return "", fmt.Errorf("toolschema: marshal schema of %s: %w", md.FullName(), err)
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
		return nil, fmt.Errorf("toolschema: recursive message %s is not supported", md.FullName())
	}
	stack[md.FullName()] = true
	defer delete(stack, md.FullName())

	props := map[string]any{}
	var required []string
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		s, err := fieldSchema(fd, stack)
		if err != nil {
			return nil, err
		}
		opts := fieldOptions(fd)
		if d := strings.TrimSpace(opts.GetDescription()); d != "" {
			s["description"] = d
		}
		name := string(fd.Name())
		props[name] = s
		if opts.GetRequired() {
			required = append(required, name)
		}
	}
	out := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		out["required"] = required
	}
	if d := strings.TrimSpace(messageOptions(md).GetDescription()); d != "" {
		out["description"] = d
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
		return map[string]any{"type": "string", "enum": enumValues(fd.Enum())}, nil
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return messageSchema(fd.Message(), stack)
	}
	return nil, fmt.Errorf("toolschema: unsupported field kind %s for %s", fd.Kind(), fd.FullName())
}

// enumValues is what a model may send for an enum: the (llm.v1.value) strings
// when any value declares one, otherwise every value's name.
func enumValues(ed protoreflect.EnumDescriptor) []string {
	vals := ed.Values()
	var short, names []string
	for i := 0; i < vals.Len(); i++ {
		v := vals.Get(i)
		names = append(names, string(v.Name()))
		if s := enumValueOption(v); s != "" {
			short = append(short, s)
		}
	}
	if len(short) > 0 {
		return short
	}
	return names
}

func fieldOptions(fd protoreflect.FieldDescriptor) *llmv1.ToolFieldOptions {
	opts, _ := fd.Options().(*descriptorpb.FieldOptions)
	if opts == nil {
		return nil
	}
	out, _ := proto.GetExtension(opts, llmv1.E_Field).(*llmv1.ToolFieldOptions)
	return out
}

func messageOptions(md protoreflect.MessageDescriptor) *llmv1.ToolMessageOptions {
	opts, _ := md.Options().(*descriptorpb.MessageOptions)
	if opts == nil {
		return nil
	}
	out, _ := proto.GetExtension(opts, llmv1.E_Message).(*llmv1.ToolMessageOptions)
	return out
}

func enumValueOption(v protoreflect.EnumValueDescriptor) string {
	opts, _ := v.Options().(*descriptorpb.EnumValueOptions)
	if opts == nil {
		return ""
	}
	s, _ := proto.GetExtension(opts, llmv1.E_Value).(string)
	return strings.TrimSpace(s)
}

// Unmarshal decodes JSON a model produced for m's schema (see ForMessage) into
// m: enum strings the model was shown ((llm.v1.value)) are mapped to enum
// names, then protojson decodes it, rejecting unknown fields. Field names may
// be snake_case or protojson's lowerCamelCase.
func Unmarshal(raw []byte, m proto.Message) error {
	doc := bytes.TrimSpace(raw)
	if len(doc) == 0 || bytes.Equal(doc, []byte("null")) {
		doc = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber() // keep 64-bit integers exact
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	mapEnumValues(v, m.ProtoReflect().Descriptor())
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("re-encode arguments: %w", err)
	}
	return protojson.Unmarshal(b, m)
}

// Marshal encodes m as the JSON a model sees for m's schema (see ForMessage),
// the inverse of Unmarshal: proto field names (snake_case), enum values as
// their (llm.v1.value) strings when declared, unset fields left out. Use it
// to hand a decoded arguments message to code that reads JSON fields.
func Marshal(m proto.Message) ([]byte, error) {
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("toolschema: marshal %s: %w", m.ProtoReflect().Descriptor().FullName(), err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("toolschema: re-decode %s: %w", m.ProtoReflect().Descriptor().FullName(), err)
	}
	mapEnumNames(v, m.ProtoReflect().Descriptor())
	return json.Marshal(v)
}

// mapEnumNames rewrites, in place, every enum value name to its
// (llm.v1.value) string, where the value declares one.
func mapEnumNames(v any, md protoreflect.MessageDescriptor) {
	obj, ok := v.(map[string]any)
	if !ok || strings.HasPrefix(string(md.FullName()), "google.protobuf.") {
		return
	}
	fields := md.Fields()
	for k, val := range obj {
		fd := fields.ByName(protoreflect.Name(k))
		if fd == nil {
			continue
		}
		switch {
		case fd.IsMap():
			if m, ok := val.(map[string]any); ok {
				for mk, mv := range m {
					m[mk] = mapEnumName(fd.MapValue(), mv)
				}
			}
		case fd.IsList():
			if l, ok := val.([]any); ok {
				for i := range l {
					l[i] = mapEnumName(fd, l[i])
				}
			}
		default:
			obj[k] = mapEnumName(fd, val)
		}
	}
}

func mapEnumName(fd protoreflect.FieldDescriptor, v any) any {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		if s, ok := v.(string); ok {
			if ev := fd.Enum().Values().ByName(protoreflect.Name(s)); ev != nil {
				if short := enumValueOption(ev); short != "" {
					return short
				}
			}
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		mapEnumNames(v, fd.Message())
	}
	return v
}

// mapEnumValues rewrites, in place, every enum field given as an
// (llm.v1.value) string to the value's name, which protojson accepts.
func mapEnumValues(v any, md protoreflect.MessageDescriptor) {
	obj, ok := v.(map[string]any)
	if !ok || strings.HasPrefix(string(md.FullName()), "google.protobuf.") {
		return
	}
	fields := md.Fields()
	for k, val := range obj {
		fd := fields.ByName(protoreflect.Name(k))
		if fd == nil {
			fd = fields.ByJSONName(k)
		}
		if fd == nil {
			continue // protojson reports the unknown field
		}
		switch {
		case fd.IsMap():
			if m, ok := val.(map[string]any); ok {
				for mk, mv := range m {
					m[mk] = mapEnumValue(fd.MapValue(), mv)
				}
			}
		case fd.IsList():
			if l, ok := val.([]any); ok {
				for i := range l {
					l[i] = mapEnumValue(fd, l[i])
				}
			}
		default:
			obj[k] = mapEnumValue(fd, val)
		}
	}
}

func mapEnumValue(fd protoreflect.FieldDescriptor, v any) any {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		if s, ok := v.(string); ok {
			vals := fd.Enum().Values()
			for i := 0; i < vals.Len(); i++ {
				if ev := vals.Get(i); enumValueOption(ev) == s {
					return string(ev.Name())
				}
			}
		}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		mapEnumValues(v, fd.Message())
	}
	return v
}

// ArgumentsMessageFor describes m's type as a ToolArgumentsMessage: its full
// name and a descriptor set holding its file and every file that imports.
// This is how a Go tool declares its arguments; clients in other languages
// build the same from their generated code.
func ArgumentsMessageFor(m proto.Message) (*llmv1.ToolArgumentsMessage, error) {
	if m == nil {
		return nil, errors.New("toolschema: nil message")
	}
	md := m.ProtoReflect().Descriptor()
	set := FileDescriptorSetFor(md.ParentFile())
	b, err := proto.Marshal(set)
	if err != nil {
		return nil, fmt.Errorf("toolschema: marshal descriptor set of %s: %w", md.FullName(), err)
	}
	return &llmv1.ToolArgumentsMessage{MessageName: string(md.FullName()), FileDescriptorSet: b}, nil
}

// FileDescriptorSetFor returns fd and every file it imports, transitively,
// dependencies first.
func FileDescriptorSetFor(fd protoreflect.FileDescriptor) *descriptorpb.FileDescriptorSet {
	set := &descriptorpb.FileDescriptorSet{}
	seen := map[string]bool{}
	var visit func(f protoreflect.FileDescriptor)
	visit = func(f protoreflect.FileDescriptor) {
		if seen[f.Path()] {
			return
		}
		seen[f.Path()] = true
		imports := f.Imports()
		for i := 0; i < imports.Len(); i++ {
			visit(imports.Get(i).FileDescriptor)
		}
		set.File = append(set.File, protodesc.ToFileDescriptorProto(f))
	}
	visit(fd)
	return set
}

// ResolveMessage finds the arguments message an ToolArgumentsMessage names in
// its descriptor set. Imports missing from the set are taken from the files
// linked into this binary when it has them (well-known types,
// llmv1/tool_args.proto), so a client may leave those out.
func ResolveMessage(am *llmv1.ToolArgumentsMessage) (protoreflect.MessageDescriptor, error) {
	name := strings.TrimSpace(am.GetMessageName())
	if name == "" {
		return nil, errors.New("arguments_message.message_name is required")
	}
	set := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(am.GetFileDescriptorSet(), set); err != nil {
		return nil, fmt.Errorf("arguments_message.file_descriptor_set: %w", err)
	}
	addLinkedImports(set)
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, fmt.Errorf("arguments_message.file_descriptor_set: %w", err)
	}
	d, err := files.FindDescriptorByName(protoreflect.FullName(name))
	if err != nil {
		return nil, fmt.Errorf("arguments_message: message %q is not in the descriptor set", name)
	}
	md, ok := d.(protoreflect.MessageDescriptor)
	if !ok {
		return nil, fmt.Errorf("arguments_message: %q is not a message", name)
	}
	return md, nil
}

func addLinkedImports(set *descriptorpb.FileDescriptorSet) {
	have := map[string]bool{}
	for _, f := range set.GetFile() {
		have[f.GetName()] = true
	}
	for i := 0; i < len(set.File); i++ { // set.File grows as imports are added
		for _, dep := range set.File[i].GetDependency() {
			if have[dep] {
				continue
			}
			linked, err := protoregistry.GlobalFiles.FindFileByPath(dep)
			if err != nil {
				continue // protodesc.NewFiles reports the missing import
			}
			have[dep] = true
			set.File = append(set.File, protodesc.ToFileDescriptorProto(linked))
		}
	}
}

// Resolve returns def ready to register: when it declares its arguments as a
// proto message, parameters_schema_json is generated from it (replacing any
// value given), and the schema is checked with CheckObjectSchema either way.
// def is not modified.
func Resolve(def *llmv1.ToolDefinition) (*llmv1.ToolDefinition, error) {
	if def == nil {
		return nil, errors.New("tool definition is nil")
	}
	out := proto.Clone(def).(*llmv1.ToolDefinition)
	if am := def.GetArgumentsMessage(); am != nil {
		md, err := ResolveMessage(am)
		if err != nil {
			return nil, err
		}
		schema, err := ForMessage(md)
		if err != nil {
			return nil, fmt.Errorf("arguments_message %s: %w", md.FullName(), err)
		}
		out.ParametersSchemaJson = schema
	}
	if err := CheckObjectSchema(out.GetParametersSchemaJson()); err != nil {
		return nil, fmt.Errorf("parameters %w", err)
	}
	return out, nil
}
