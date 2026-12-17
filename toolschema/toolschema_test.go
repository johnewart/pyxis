package toolschema

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type sampleArgs struct {
	ID     string            `json:"id" jsonschema_description:"The item's id."`
	Status string            `json:"status" jsonschema:"enum=pending,enum=done"`
	Limit  int               `json:"limit,omitempty"`
	Filter map[string]any    `json:"filter,omitempty"`
	Tags   []string          `json:"tags,omitempty"`
	Nested *sampleNested     `json:"nested,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

type sampleNested struct {
	Name string `json:"name"`
}

func TestForGeneratesAnInlineObjectSchema(t *testing.T) {
	raw, err := For[sampleArgs]()
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Type                 string                    `json:"type"`
		Properties           map[string]map[string]any `json:"properties"`
		Required             []string                  `json:"required"`
		AdditionalProperties *bool                     `json:"additionalProperties"`
		Schema               string                    `json:"$schema"`
		Defs                 map[string]any            `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	if s.Type != "object" || s.AdditionalProperties == nil || *s.AdditionalProperties {
		t.Fatalf("want a closed object schema, got %s", raw)
	}
	if s.Schema != "" || s.Defs != nil || strings.Contains(raw, "$ref") {
		t.Fatalf("schema must be inline with no $schema, $defs or $ref: %s", raw)
	}
	req := slices.Clone(s.Required)
	slices.Sort(req)
	if !slices.Equal(req, []string{"id", "status"}) {
		t.Fatalf("required = %v, want [id status]", s.Required)
	}
	if s.Properties["id"]["description"] != "The item's id." {
		t.Fatalf("id description missing: %v", s.Properties["id"])
	}
	if enum, _ := s.Properties["status"]["enum"].([]any); len(enum) != 2 {
		t.Fatalf("status enum missing: %v", s.Properties["status"])
	}
}

func TestForRejectsNonStructs(t *testing.T) {
	if _, err := For[string](); err == nil {
		t.Fatal("want an error for a non-struct type")
	}
	if _, err := For[*sampleNested](); err != nil {
		t.Fatalf("a pointer to a struct is fine: %v", err)
	}
}

func TestValidateReportsWhereArgumentsAreWrong(t *testing.T) {
	raw, err := For[sampleArgs]()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Compile(raw)
	if err != nil {
		t.Fatal(err)
	}
	if errs := s.Validate([]byte(`{"id":"a","status":"done","filter":{"x":1}}`)); len(errs) != 0 {
		t.Fatalf("valid document rejected: %v", errs)
	}
	for doc, want := range map[string]string{
		`{"status":"done"}`:                         "id",
		`{"id":"a","status":"maybe"}`:              "/status",
		`{"id":"a","status":"done","extra":true}`:  "extra",
		`{"id":7,"status":"done"}`:                  "/id",
		`not json`:                                  "not valid JSON",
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

func TestCompileRejectsInvalidSchemas(t *testing.T) {
	for _, raw := range []string{`{"type":`, `{"type":"obj"}`, `{"type":"object","required":"id"}`} {
		if _, err := Compile(raw); err == nil {
			t.Errorf("%s: want a compile error", raw)
		}
	}
}
