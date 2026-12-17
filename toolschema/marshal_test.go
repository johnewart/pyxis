package toolschema

import (
	"encoding/json"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"google.golang.org/protobuf/proto"
)

// Marshal is the inverse of Unmarshal: it gives back the JSON the model sent,
// with proto field names and short enum values.
func TestMarshalIsTheInverseOfUnmarshal(t *testing.T) {
	m := &llmv1.AskUserArgs{
		Title:         "Pick",
		Type:          llmv1.AskUserKindArg_ASK_USER_KIND_ARG_CHOICE,
		Options:       []*llmv1.AskUserOptionArg{{Label: "A"}},
		AllowMultiple: true,
	}
	b, err := Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["type"] != "choice" || got["allow_multiple"] != true || got["title"] != "Pick" {
		t.Fatalf("Marshal = %s", b)
	}
	if _, ok := got["text"]; ok {
		t.Fatalf("unset field emitted: %s", b)
	}
	back := &llmv1.AskUserArgs{}
	if err := Unmarshal(b, back); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(m, back) {
		t.Fatalf("round trip: %v != %v", back, m)
	}
}
