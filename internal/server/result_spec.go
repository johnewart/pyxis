package server

import (
	"encoding/json"
	"fmt"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// resultSubmission tracks the result contract of one ChatStream turn: the
// synthetic submit_result tool, validation of each submission and the
// correction budget. submit_result is handled in-process only; it is never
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

// withTool returns tools plus submit_result (never filtered by policy: it is
// appended after policy filtering).
func (r *resultSubmission) withTool(tools []*llmv1.ToolDefinition) []*llmv1.ToolDefinition {
	out := make([]*llmv1.ToolDefinition, 0, len(tools)+1)
	for _, t := range tools {
		if t.GetName() != common.SubmitResultToolName {
			out = append(out, t)
		}
	}
	return append(out, r.def)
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

// setReplyConformance records whether a reply to a JSON_SCHEMA request
// conforms to the schema. Left unset when no schema applies or the reply is a
// tool-call round.
func setReplyConformance(opt *llmv1.CallOptions, reply *llmv1.AssistantReply) {
	if reply == nil || len(reply.GetToolCalls()) > 0 {
		return
	}
	rf, ok := common.PickResponseFormat(opt)
	if !ok || len(rf.Schema) == 0 {
		return
	}
	reply.Conforms = proto.Bool(len(common.ValidateAgainstSchema(rf.Schema, reply.GetContent())) == 0)
}
