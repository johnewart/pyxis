package server

import (
	"errors"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolschema"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Every JSON Schema a request carries is checked where it enters, with the
// one schema check (toolschema.CheckObjectSchema), the same check tool
// registration uses. A bad schema is an InvalidArgument for the caller, never
// a silent downgrade or a failure later in the turn or pipeline.

// validateCallOptions checks the schemas in a request's call options: a
// JSON_SCHEMA response format must carry a schema, and it must be a valid
// JSON Schema of an object.
func validateCallOptions(opt *llmv1.CallOptions) error {
	rf := opt.GetResponseFormat()
	if rf.GetKind() != llmv1.ResponseFormat_RESPONSE_FORMAT_KIND_JSON_SCHEMA {
		return nil
	}
	if strings.TrimSpace(rf.GetJsonSchema()) == "" {
		return status.Error(codes.InvalidArgument, "response_format: kind JSON_SCHEMA requires json_schema")
	}
	if err := toolschema.CheckObjectSchema(rf.GetJsonSchema()); err != nil {
		return status.Errorf(codes.InvalidArgument, "response_format.json_schema: %v", err)
	}
	return nil
}

// checkResultSpecSchema checks a turn or pipeline-step result spec: it must
// carry a schema, and it must be a valid JSON Schema of an object.
func checkResultSpecSchema(rs *llmv1.ResultSpec) error {
	if strings.TrimSpace(rs.GetJsonSchema()) == "" {
		return errors.New("json_schema is required")
	}
	return toolschema.CheckObjectSchema(rs.GetJsonSchema())
}
