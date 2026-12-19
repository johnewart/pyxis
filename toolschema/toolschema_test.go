package toolschema

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

type schemaDoc struct {
	Type                 string                    `json:"type"`
	Properties           map[string]map[string]any `json:"properties"`
	Required             []string                  `json:"required"`
	AdditionalProperties *bool                     `json:"additionalProperties"`
}

// askDescriptor builds, at run time, a result-style message that uses the
// tool_args.proto options: pyxis itself has no generated message left that
// does, since tool arguments are structs.
func askDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	fieldOpts := func(o *llmv1.ToolFieldOptions) *descriptorpb.FieldOptions {
		opts := &descriptorpb.FieldOptions{}
		proto.SetExtension(opts, llmv1.E_Field, o)
		return opts
	}
	enumOpts := func(v string) *descriptorpb.EnumValueOptions {
		opts := &descriptorpb.EnumValueOptions{}
		proto.SetExtension(opts, llmv1.E_Value, v)
		return opts
	}
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	fdp := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("test/ask.proto"),
		Package:    proto.String("test.v1"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"llmv1/tool_args.proto"},
		EnumType: []*descriptorpb.EnumDescriptorProto{{
			Name: proto.String("Kind"),
			Value: []*descriptorpb.EnumValueDescriptorProto{
				{Name: proto.String("KIND_UNSPECIFIED"), Number: proto.Int32(0)},
				{Name: proto.String("KIND_TEXT"), Number: proto.Int32(1), Options: enumOpts("text")},
				{Name: proto.String("KIND_CHOICE"), Number: proto.Int32(2), Options: enumOpts("choice")},
			},
		}},
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Option"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("label"), JsonName: proto.String("label"), Number: proto.Int32(1), Label: &opt, Type: &str,
						Options: fieldOpts(&llmv1.ToolFieldOptions{Required: true})},
				},
			},
			{
				Name: proto.String("Ask"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("title"), JsonName: proto.String("title"), Number: proto.Int32(1), Label: &opt, Type: &str,
						Options: fieldOpts(&llmv1.ToolFieldOptions{Required: true, Description: "One or two sentences."})},
					{Name: proto.String("type"), JsonName: proto.String("type"), Number: proto.Int32(2), Label: &opt,
						Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".test.v1.Kind"),
						Options: fieldOpts(&llmv1.ToolFieldOptions{Required: true})},
					{Name: proto.String("options"), JsonName: proto.String("options"), Number: proto.Int32(3), Label: &rep,
						Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".test.v1.Option")},
					{Name: proto.String("allow_multiple"), JsonName: proto.String("allowMultiple"), Number: proto.Int32(4), Label: &opt,
						Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return fd.Messages().ByName("Ask")
}

func mustSchema(t *testing.T, md protoreflect.MessageDescriptor) (string, schemaDoc) {
	t.Helper()
	raw, err := ForMessage(md)
	if err != nil {
		t.Fatal(err)
	}
	var s schemaDoc
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return raw, s
}

func TestForMessageAppliesTheToolOptions(t *testing.T) {
	raw, s := mustSchema(t, askDescriptor(t))
	if s.Type != "object" || s.AdditionalProperties == nil || *s.AdditionalProperties {
		t.Fatalf("want a closed object schema: %s", raw)
	}
	var props []string
	for p := range s.Properties {
		props = append(props, p)
	}
	slices.Sort(props)
	want := []string{"allow_multiple", "options", "title", "type"}
	if !slices.Equal(props, want) {
		t.Fatalf("properties = %v, want snake_case %v", props, want)
	}
	if !slices.Equal(s.Required, []string{"title", "type"}) {
		t.Fatalf("required = %v", s.Required)
	}
	if enum, _ := s.Properties["type"]["enum"].([]any); !slices.Equal(enum, []any{"text", "choice"}) {
		t.Fatalf("type enum = %v, want the short values", s.Properties["type"]["enum"])
	}
	if !strings.HasPrefix(s.Properties["title"]["description"].(string), "One or two sentences") {
		t.Fatalf("title description missing: %v", s.Properties["title"])
	}
	opt, _ := s.Properties["options"]["items"].(map[string]any)
	if opt["additionalProperties"] != false || !slices.Equal(opt["required"].([]any), []any{"label"}) {
		t.Fatalf("nested option schema: %v", opt)
	}
	if _, err := Compile(raw); err != nil {
		t.Fatalf("generated schema does not compile: %v", err)
	}
}

func TestForMessageWithoutOptionsUsesEnumNames(t *testing.T) {
	// ToolClassification has no (llm.v1.value) options: names are offered.
	_, s := mustSchema(t, (&llmv1.ToolDefinition{}).ProtoReflect().Descriptor())
	enum, _ := s.Properties["classification"]["enum"].([]any)
	if !slices.Contains(enum, any("TOOL_CLASSIFICATION_QUERY")) {
		t.Fatalf("classification enum = %v", enum)
	}
	if len(s.Required) != 0 {
		t.Fatalf("no field declares required, got %v", s.Required)
	}
	if _, ok := s.Properties["arguments_message"]; ok {
		t.Fatal("arguments_message is removed and must not be offered")
	}
}

func TestUnmarshalMapsShortEnumValues(t *testing.T) {
	md := askDescriptor(t)
	a := dynamicpb.NewMessage(md)
	if err := Unmarshal([]byte(`{"title":"Q","type":"choice","options":[{"label":"A"}],"allow_multiple":true}`), a); err != nil {
		t.Fatal(err)
	}
	kind := a.Get(md.Fields().ByName("type")).Enum()
	if kind != 2 || !a.Get(md.Fields().ByName("allow_multiple")).Bool() {
		t.Fatalf("decoded %v", a)
	}
	if err := Unmarshal([]byte(`{"title":"Q","extra":1}`), dynamicpb.NewMessage(md)); err == nil {
		t.Fatal("unknown field must be rejected")
	}
}

func TestResolveRefusesBadSchemaString(t *testing.T) {
	for _, bad := range []string{`{"type":`, `[]`, `{"type":"string"}`, `{"type":"obj"}`} {
		if _, err := Resolve(&llmv1.ToolDefinition{Name: "remote", ParametersSchemaJson: bad}); err == nil {
			t.Errorf("%q: want a refusal", bad)
		}
	}
	def := &llmv1.ToolDefinition{Name: "remote", ParametersSchemaJson: `{"type":"object","properties":{"a":{"type":"string"}}}`}
	got, err := Resolve(def)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetParametersSchemaJson() != def.GetParametersSchemaJson() || got == def {
		t.Fatalf("Resolve must return a copy with the schema kept: %v", got)
	}
	if _, err := Resolve(nil); err == nil {
		t.Fatal("nil definition must be refused")
	}
}

// A definition stored before field 20 (arguments_message) was removed still
// carries it on the wire. It must load, with parameters_schema_json intact.
func TestResolveLoadsStoredDefinitionWithReservedField20(t *testing.T) {
	const schema = `{"type":"object","properties":{"a":{"type":"string"}}}`
	b, err := proto.Marshal(&llmv1.ToolDefinition{Name: "old", Description: "d", ParametersSchemaJson: schema})
	if err != nil {
		t.Fatal(err)
	}
	// Field 20, a length-delimited message: ToolArgumentsMessage{message_name: "x.v1.Args"}.
	var am []byte
	am = protowire.AppendTag(am, 1, protowire.BytesType)
	am = protowire.AppendString(am, "x.v1.Args")
	b = protowire.AppendTag(b, 20, protowire.BytesType)
	b = protowire.AppendBytes(b, am)

	var def llmv1.ToolDefinition
	if err := proto.Unmarshal(b, &def); err != nil {
		t.Fatalf("stored definition with field 20 must load: %v", err)
	}
	if def.GetName() != "old" || def.GetParametersSchemaJson() != schema {
		t.Fatalf("loaded %v", &def)
	}
	got, err := Resolve(&def)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetParametersSchemaJson() != schema {
		t.Fatalf("schema = %s", got.GetParametersSchemaJson())
	}
}

func TestValidateReportsWhereArgumentsAreWrong(t *testing.T) {
	raw, _ := mustSchema(t, askDescriptor(t))
	s, err := Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := s.Validate([]byte(`{"title":"a","type":"text"}`)); len(errs) != 0 {
		t.Fatalf("valid document rejected: %v", errs)
	}
	for doc, want := range map[string]string{
		`{"type":"text"}`:                   "title",
		`{"title":"a","type":"done"}`:       "/type",
		`{"title":"a","type":"text","x":1}`: "x",
		`{"title":7,"type":"text"}`:         "/title",
		`not json`:                          "not valid JSON",
	} {
		errs := s.Validate([]byte(doc))
		if len(errs) == 0 || !strings.Contains(strings.Join(errs, "; "), want) {
			t.Errorf("%s: want an error mentioning %q, got %v", doc, want, errs)
		}
	}
}

func TestCheckObjectSchema(t *testing.T) {
	for _, ok := range []string{``, `  `, `{}`, `{"type":"object"}`, `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`} {
		if err := CheckObjectSchema(ok); err != nil {
			t.Errorf("%q: want ok, got %v", ok, err)
		}
	}
	for _, bad := range []string{`{"type":`, `[]`, `"x"`, `{"type":"string"}`, `{"type":"obj"}`, `{"type":"object","required":"a"}`} {
		if err := CheckObjectSchema(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
