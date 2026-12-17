package server

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Regression: a JSON_SCHEMA response format with a schema that was not a usable
// JSON Schema used to be silently downgraded to "any JSON" (only json.Valid
// was checked). It is now refused where it enters.
func TestValidateCallOptionsChecksResponseFormatSchema(t *testing.T) {
	js := func(schema string) *llmv1.CallOptions {
		return &llmv1.CallOptions{ResponseFormat: &llmv1.ResponseFormat{
			Kind: llmv1.ResponseFormat_RESPONSE_FORMAT_KIND_JSON_SCHEMA, JsonSchema: schema,
		}}
	}
	for name, opt := range map[string]*llmv1.CallOptions{
		"nil options": nil,
		"no format":   {},
		"json object": {ResponseFormat: &llmv1.ResponseFormat{Kind: llmv1.ResponseFormat_RESPONSE_FORMAT_KIND_JSON_OBJECT}},
		"good schema": js(`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`),
	} {
		if err := validateCallOptions(opt); err != nil {
			t.Errorf("%s: want ok, got %v", name, err)
		}
	}
	for name, opt := range map[string]*llmv1.CallOptions{
		"empty schema":     js(""),
		"not json":         js(`{"type":`),
		"not an object":    js(`{"type":"string"}`),
		"does not compile": js(`{"type":"object","required":"a"}`),
	} {
		if err := validateCallOptions(opt); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: want InvalidArgument, got %v", name, err)
		}
	}
}

func TestCheckResultSpecSchema(t *testing.T) {
	if err := checkResultSpecSchema(&llmv1.ResultSpec{JsonSchema: `{"type":"object"}`}); err != nil {
		t.Fatalf("valid spec: %v", err)
	}
	for _, bad := range []string{"", `{"type":`, `{"type":"object","required":"x"}`} {
		if err := checkResultSpecSchema(&llmv1.ResultSpec{JsonSchema: bad}); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
