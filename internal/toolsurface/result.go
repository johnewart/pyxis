package toolsurface

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// resultSubmission tracks the result contract of one turn: the synthetic
// submit_result tool, validation of each submission and the correction budget.
// It is the handler a Turn registers for submit_result; it is never
// dispatched to the tool hub or handlers.
type resultSubmission struct {
	def         *llmv1.ToolDefinition
	schema      json.RawMessage
	max         int
	corrections int
	accepted    bool
	invalid     bool
	json        string
	lastErrors  []string
	// recoveredFromText is set when the accepted result came from the final
	// assistant text instead of a submit_result call.
	recoveredFromText bool
	// nudged is set once the model was reminded to call submit_result.
	nudged bool
}

// ResultNudgeMessage is the one follow-up sent to a model that ended a turn
// without submitting a result.
const ResultNudgeMessage = "Your last message did not contain a valid result. Call the " +
	common.SubmitResultToolName + " tool now with your result as its arguments."

const textNotValidReason = "final message was not valid JSON for the schema"

var fencedBlock = regexp.MustCompile("(?s)```(?:json)?[ \\t]*\\r?\\n(.*?)```")

// candidateFromText returns the JSON candidate in a final message: the whole
// trimmed text, else the content of the single fenced block when exactly one.
func candidateFromText(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return trimmed
	}
	if json.Valid([]byte(trimmed)) {
		return trimmed
	}
	if m := fencedBlock.FindAllStringSubmatch(trimmed, -1); len(m) == 1 {
		return strings.TrimSpace(m[0][1])
	}
	return trimmed
}

// recoverFromText tries the final assistant text as the result. On success it
// marks the submission accepted and recovered from text. On failure it sets
// lastErrors to why the text did not count and returns false.
func (r *resultSubmission) recoverFromText(text string) bool {
	candidate := candidateFromText(text)
	errs := common.ValidateAgainstSchema(r.schema, candidate)
	if len(errs) == 0 {
		r.accepted = true
		r.recoveredFromText = true
		r.json = candidate
		r.lastErrors = nil
		return true
	}
	if len(errs) > 3 {
		errs = errs[:3]
	}
	r.lastErrors = append([]string{textNotValidReason}, errs...)
	return false
}

func newResultSubmission(spec *llmv1.ResultSpec) (*resultSubmission, error) {
	def, err := common.SubmitResultTool(spec)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	return &resultSubmission{
		def:    def,
		schema: json.RawMessage(def.GetParametersSchemaJson()),
		max:    common.EffectiveMaxCorrections(spec),
	}, nil
}

// submit validates one submission and returns the tool result content for the
// model. After it returns, accepted or invalid is set when the turn must end.
// onCorrection is called for each rejected submission.
func (r *resultSubmission) submit(args string, onCorrection func()) string {
	errs := common.ValidateAgainstSchema(r.schema, args)
	if len(errs) == 0 {
		r.accepted = true
		r.json = args
		r.lastErrors = nil
		return "Result accepted."
	}
	r.lastErrors = errs
	r.corrections++
	if onCorrection != nil {
		onCorrection()
	}
	if r.corrections > r.max {
		r.invalid = true
		return fmt.Sprintf("Result rejected and the correction limit (%d) was exceeded:\n- %s", r.max, strings.Join(errs, "\n- "))
	}
	return fmt.Sprintf("Result rejected by schema validation. Fix these errors and call %s again:\n- %s",
		common.SubmitResultToolName, strings.Join(errs, "\n- "))
}

// turnResult builds the final frame payload and its metrics outcome label.
func (r *resultSubmission) turnResult(canceled bool) (*llmv1.TurnResult, string) {
	tr := &llmv1.TurnResult{}
	if len(r.lastErrors) > 0 {
		tr.LastErrors = &llmv1.ResultValidationErrors{Errors: r.lastErrors}
	}
	switch {
	case r.accepted:
		tr.Outcome = &llmv1.TurnResult_Json{Json: r.json}
		tr.RecoveredFromText = r.recoveredFromText
		return tr, "valid"
	case canceled:
		tr.Outcome = &llmv1.TurnResult_Failure{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_CANCELED}
		return tr, "canceled"
	case r.invalid:
		tr.Outcome = &llmv1.TurnResult_Failure{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_INVALID}
		return tr, "invalid"
	default:
		tr.Outcome = &llmv1.TurnResult_Failure{Failure: llmv1.TurnResultFailure_TURN_RESULT_FAILURE_NOT_SUBMITTED}
		return tr, "not_submitted"
	}
}
