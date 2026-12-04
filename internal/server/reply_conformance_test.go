package server

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestSetReplyConformance(t *testing.T) {
	opt := &llmv1.CallOptions{ResponseFormat: &llmv1.ResponseFormat{
		Kind:       llmv1.ResponseFormat_RESPONSE_FORMAT_KIND_JSON_SCHEMA,
		JsonSchema: resultTestSchema,
	}}
	ok := &llmv1.AssistantReply{Content: `{"answer":"a","n":1}`}
	setReplyConformance(opt, ok)
	if ok.Conforms == nil || !ok.GetConforms() {
		t.Fatal("conforming reply should report true")
	}
	bad := &llmv1.AssistantReply{Content: `{"answer":1}`}
	setReplyConformance(opt, bad)
	if bad.Conforms == nil || bad.GetConforms() {
		t.Fatal("non-conforming reply should report false")
	}
	none := &llmv1.AssistantReply{Content: "hi"}
	setReplyConformance(&llmv1.CallOptions{}, none)
	if none.Conforms != nil {
		t.Fatal("no schema must leave conforms unset")
	}
}
