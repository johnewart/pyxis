package toolschema

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Marshal is the inverse of Unmarshal: it gives back the JSON the model sent,
// with proto field names and short enum values.
func TestMarshalIsTheInverseOfUnmarshal(t *testing.T) {
	md := askDescriptor(t)
	m := dynamicpb.NewMessage(md)
	if err := Unmarshal([]byte(`{"title":"Pick","type":"choice","options":[{"label":"A"}],"allow_multiple":true}`), m); err != nil {
		t.Fatal(err)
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
	back := dynamicpb.NewMessage(md)
	if err := Unmarshal(b, back); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(m, back) {
		t.Fatalf("round trip: %v != %v", back, m)
	}
}
