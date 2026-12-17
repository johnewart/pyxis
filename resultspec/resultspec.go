// Package resultspec builds llmv1.ResultSpec values from proto messages and
// decodes a TurnResult back into a proto message. The schema comes from
// toolschema, the one generator for tool arguments and results, so the
// options in llmv1/tool_args.proto apply here too.
package resultspec

import (
	"errors"
	"fmt"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolschema"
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
// descriptor (toolschema.ForMessage).
func SchemaFor(md protoreflect.MessageDescriptor) (string, error) {
	return toolschema.ForMessage(md)
}

// DecodeResult decodes the JSON of a successful TurnResult into out
// (toolschema.Unmarshal). A failure result (or nil result) returns a
// *ResultError.
func DecodeResult(tr *llmv1.TurnResult, out proto.Message) error {
	if tr == nil {
		return &ResultError{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_UNSPECIFIED}
	}
	if _, ok := tr.GetOutcome().(*llmv1.TurnResult_Json); !ok {
		return &ResultError{Failure: tr.GetFailure(), Errors: tr.GetLastErrors().GetErrors()}
	}
	if err := toolschema.Unmarshal([]byte(tr.GetJson()), out); err != nil {
		return fmt.Errorf("resultspec: decode result: %w", err)
	}
	return nil
}
