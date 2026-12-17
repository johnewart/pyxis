package toolschema

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

type schemaDoc struct {
	Type                 string                    `json:"type"`
	Properties           map[string]map[string]any `json:"properties"`
	Required             []string                  `json:"required"`
	AdditionalProperties *bool                     `json:"additionalProperties"`
}

func mustSchema(t *testing.T, m proto.Message) (string, schemaDoc) {
	t.Helper()
	raw, err := ForMessage(m.ProtoReflect().Descriptor())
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
	raw, s := mustSchema(t, &llmv1.AskUserArgs{})
	if s.Type != "object" || s.AdditionalProperties == nil || *s.AdditionalProperties {
		t.Fatalf("want a closed object schema: %s", raw)
	}
	var props []string
	for p := range s.Properties {
		props = append(props, p)
	}
	slices.Sort(props)
	want := []string{"accepted_mime_types", "allow_additional_text", "allow_multiple", "choices", "options", "text", "title", "type"}
	if !slices.Equal(props, want) {
		t.Fatalf("properties = %v, want snake_case %v", props, want)
	}
	if !slices.Equal(s.Required, []string{"title", "type"}) {
		t.Fatalf("required = %v", s.Required)
	}
	if enum, _ := s.Properties["type"]["enum"].([]any); !slices.Equal(enum, []any{"text", "choice", "file"}) {
		t.Fatalf("type enum = %v, want the short values", s.Properties["type"]["enum"])
	}
	if !strings.HasPrefix(s.Properties["text"]["description"].(string), "One or two sentences") {
		t.Fatalf("text description missing: %v", s.Properties["text"])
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
	_, s := mustSchema(t, &llmv1.ToolDefinition{})
	enum, _ := s.Properties["classification"]["enum"].([]any)
	if !slices.Contains(enum, any("TOOL_CLASSIFICATION_QUERY")) {
		t.Fatalf("classification enum = %v", enum)
	}
	if len(s.Required) != 0 {
		t.Fatalf("no field declares required, got %v", s.Required)
	}
}

func TestUnmarshalMapsShortEnumValues(t *testing.T) {
	var a llmv1.AskUserArgs
	if err := Unmarshal([]byte(`{"title":"Q","type":"choice","options":[{"label":"A"}],"allow_multiple":true}`), &a); err != nil {
		t.Fatal(err)
	}
	if a.GetType() != llmv1.AskUserKindArg_ASK_USER_KIND_ARG_CHOICE || !a.GetAllowMultiple() || a.GetOptions()[0].GetLabel() != "A" {
		t.Fatalf("decoded %v", &a)
	}
	var u llmv1.UpdateTodoArgs
	if err := Unmarshal([]byte(`{"id":"t1","status":"in_progress"}`), &u); err != nil {
		t.Fatal(err)
	}
	if u.GetStatus() != llmv1.TodoStatusArg_TODO_STATUS_ARG_IN_PROGRESS {
		t.Fatalf("status = %v", u.GetStatus())
	}
	if err := Unmarshal([]byte(`{"id":"t1","extra":1}`), &u); err == nil {
		t.Fatal("unknown field must be rejected")
	}
}

func TestResolveGeneratesTheSchemaFromTheDescriptorSet(t *testing.T) {
	am, err := ArgumentsMessageFor(&llmv1.UpdateTodoArgs{})
	if err != nil {
		t.Fatal(err)
	}
	def := &llmv1.ToolDefinition{Name: "update_todo", ArgumentsMessage: am}
	got, err := Resolve(def)
	if err != nil {
		t.Fatal(err)
	}
	if def.GetParametersSchemaJson() != "" {
		t.Fatal("Resolve must not modify its input")
	}
	want, _ := ForMessage((&llmv1.UpdateTodoArgs{}).ProtoReflect().Descriptor())
	if got.GetParametersSchemaJson() != want {
		t.Fatalf("schema from the descriptor set differs from the linked message's:\n%s\n%s", got.GetParametersSchemaJson(), want)
	}
}

func TestResolveFillsLinkedImportsAndReportsMissingOnes(t *testing.T) {
	full := FileDescriptorSetFor((&llmv1.UpdateTodoArgs{}).ProtoReflect().Descriptor().ParentFile())
	// Keep only the file that defines the message: its imports
	// (llmv1/tool_args.proto, google/protobuf/descriptor.proto) are linked
	// into pyxis, so they are filled in.
	only := &descriptorpb.FileDescriptorSet{File: full.File[len(full.File)-1:]}
	b, _ := proto.Marshal(only)
	if _, err := Resolve(&llmv1.ToolDefinition{Name: "t", ArgumentsMessage: &llmv1.ToolArgumentsMessage{
		MessageName: "llm.v1.UpdateTodoArgs", FileDescriptorSet: b,
	}}); err != nil {
		t.Fatalf("linked imports should be filled in: %v", err)
	}

	// A file importing something pyxis does not have fails, naming it.
	f := proto.Clone(only.File[0]).(*descriptorpb.FileDescriptorProto)
	f.Name = proto.String("notes/v1/args.proto")
	f.Package = proto.String("notes.v1")
	f.Dependency = append(f.Dependency, "notes/v1/missing.proto")
	b, _ = proto.Marshal(&descriptorpb.FileDescriptorSet{File: []*descriptorpb.FileDescriptorProto{f}})
	_, err := Resolve(&llmv1.ToolDefinition{Name: "t", ArgumentsMessage: &llmv1.ToolArgumentsMessage{
		MessageName: "notes.v1.UpdateTodoArgs", FileDescriptorSet: b,
	}})
	if err == nil || !strings.Contains(err.Error(), "notes/v1/missing.proto") {
		t.Fatalf("want an error naming the missing import, got %v", err)
	}

	for name, am := range map[string]*llmv1.ToolArgumentsMessage{
		"no name":         {FileDescriptorSet: b},
		"unknown message": {MessageName: "llm.v1.Nope", FileDescriptorSet: mustMarshal(t, full)},
		"not a set":       {MessageName: "llm.v1.UpdateTodoArgs", FileDescriptorSet: []byte("nope")},
	} {
		if _, err := Resolve(&llmv1.ToolDefinition{Name: "t", ArgumentsMessage: am}); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestValidateReportsWhereArgumentsAreWrong(t *testing.T) {
	raw, _ := mustSchema(t, &llmv1.UpdateTodoArgs{})
	s, err := Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := s.Validate([]byte(`{"id":"a","status":"completed"}`)); len(errs) != 0 {
		t.Fatalf("valid document rejected: %v", errs)
	}
	for doc, want := range map[string]string{
		`{"status":"completed"}`:                   "id",
		`{"id":"a","status":"done"}`:               "/status",
		`{"id":"a","status":"pending","extra":1}`:  "extra",
		`{"id":7,"status":"pending"}`:              "/id",
		`not json`:                                 "not valid JSON",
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
