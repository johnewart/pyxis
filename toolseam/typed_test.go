package toolseam

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestTypedHandlerRejectsProtoMessageArguments(t *testing.T) {
	if _, _, err := TypedHandler(func(_ context.Context, _ *wrapperspb.StringValue, _ Invocation) (Result, error) {
		return Result{}, nil
	}); err == nil {
		t.Fatal("TypedHandler accepted a proto message argument type")
	}
}

type updateArgs struct {
	ID     string `json:"id" tool:"required"`
	Status string `json:"status" tool:"required" enum:"pending,in_progress,completed"`
	Count  int32  `json:"count"`
}

func TestTypedHandlerDecodesValidArguments(t *testing.T) {
	var got updateArgs
	schema, h, err := TypedHandler(func(_ context.Context, a updateArgs, _ Invocation) (Result, error) {
		got = a
		return Result{Content: "ok"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schema, `"additionalProperties":false`) {
		t.Fatalf("schema: %s", schema)
	}
	res, err := h(context.Background(), json.RawMessage(`{"id":"a","status":"completed","count":2}`), Invocation{})
	if err != nil || res.Content != "ok" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got.ID != "a" || got.Status != "completed" || got.Count != 2 {
		t.Fatalf("decoded %+v", got)
	}
}

type numArgs struct {
	Readability struct {
		MaxGrade float64 `json:"max_grade"`
	} `json:"readability"`
	Count  int64              `json:"count"`
	Params map[string]float64 `json:"params"`
	List   []float64          `json:"list"`
	Name   string             `json:"name"`
}

func TestTypedHandlerDecodesQuotedNumbers(t *testing.T) {
	var got numArgs
	_, h, err := TypedHandler(func(_ context.Context, a numArgs, _ Invocation) (Result, error) {
		got = a
		return Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	doc := `{"readability":{"max_grade":"8"},"count":"3","params":{"a":"1.5"},"list":["2",3],"name":"7"}`
	if _, err := h(context.Background(), json.RawMessage(doc), Invocation{}); err != nil {
		t.Fatal(err)
	}
	if got.Readability.MaxGrade != 8 || got.Count != 3 || got.Params["a"] != 1.5 ||
		len(got.List) != 2 || got.List[0] != 2 || got.List[1] != 3 || got.Name != "7" {
		t.Fatalf("decoded %+v", got)
	}
}

func TestTypedHandlerRejectsInvalidCalls(t *testing.T) {
	ran := false
	_, h, err := TypedHandler(func(_ context.Context, _ updateArgs, _ Invocation) (Result, error) {
		ran = true
		return Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		``:                                     "id",
		`{"status":"completed"}`:               "id",
		`{"id":"a","status":"maybe"}`:          "/status",
		`{"id":"a","status":"pending","x":1}`:  "x",
		`{"id":3,"status":"pending"}`:          "/id",
	} {
		_, err := h(context.Background(), json.RawMessage(args), Invocation{})
		if !errors.Is(err, ErrInvalidArguments) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want ErrInvalidArguments mentioning %q, got %v", args, want, err)
		}
	}
	if ran {
		t.Fatal("handler ran on invalid arguments")
	}
}
