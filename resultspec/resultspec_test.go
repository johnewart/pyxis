package resultspec

import (
	"errors"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func TestResultSpecRoundTrip(t *testing.T) {
	sample := &llmv1.ResultValidationErrors{Errors: []string{"a", "b"}}
	spec, err := ResultSpecFor(sample, 2)
	if err != nil {
		t.Fatal(err)
	}
	if spec.GetName() != "ResultValidationErrors" || spec.GetMaxCorrections() != 2 {
		t.Fatalf("bad spec: %v", spec)
	}
	if _, err := common.SubmitResultTool(spec); err != nil {
		t.Fatalf("schema not accepted by server: %v", err)
	}
	js, err := protojson.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	if errs := common.ValidateAgainstSchema([]byte(spec.GetJsonSchema()), string(js)); len(errs) != 0 {
		t.Fatalf("valid sample rejected: %v", errs)
	}
	if errs := common.ValidateAgainstSchema([]byte(spec.GetJsonSchema()), `{"errors":"x"}`); len(errs) == 0 {
		t.Fatal("invalid sample accepted")
	}
	got := &llmv1.ResultValidationErrors{}
	tr := &llmv1.TurnResult{Outcome: &llmv1.TurnResult_Json{Json: string(js)}}
	if err := DecodeResult(tr, got); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(got, sample) {
		t.Fatalf("got %v want %v", got, sample)
	}
}

func TestSchemaNestedEnum(t *testing.T) {
	spec, err := ResultSpecFor(&llmv1.TurnResult{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Schemas use the proto field names (snake_case), as tool arguments do.
	doc := `{"failure":"TURN_RESULT_FAILURE_INVALID","last_errors":{"errors":["x"]}}`
	if errs := common.ValidateAgainstSchema([]byte(spec.GetJsonSchema()), doc); len(errs) != 0 {
		t.Fatalf("rejected: %v", errs)
	}
	// Decoding accepts both the proto names and protojson's camelCase names.
	for _, js := range []string{doc, `{"failure":"TURN_RESULT_FAILURE_INVALID","lastErrors":{"errors":["x"]}}`} {
		got := &llmv1.TurnResult{}
		if err := DecodeResult(&llmv1.TurnResult{Outcome: &llmv1.TurnResult_Json{Json: js}}, got); err != nil {
			t.Fatalf("%s: %v", js, err)
		}
		if got.GetLastErrors().GetErrors()[0] != "x" || got.GetFailure() != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID {
			t.Fatalf("%s: decoded %v", js, got)
		}
	}
}

func TestDecodeResultFailure(t *testing.T) {
	tr := &llmv1.TurnResult{
		Outcome:    &llmv1.TurnResult_Failure{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID},
		LastErrors: &llmv1.ResultValidationErrors{Errors: []string{"bad"}},
	}
	err := DecodeResult(tr, &llmv1.ResultValidationErrors{})
	var re *ResultError
	if !errors.As(err, &re) || re.Failure != llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID || len(re.Errors) != 1 {
		t.Fatalf("unexpected error: %v", err)
	}
}
