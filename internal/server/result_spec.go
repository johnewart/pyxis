package server

import (
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/llm/common"
	"google.golang.org/protobuf/proto"
)

// The result contract (submit_result, validation, correction budget) lives in
// internal/toolsurface: ChatStream starts its Turn with TurnOptions.ResultSpec
// and routes submit_result through Surface.Call.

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
