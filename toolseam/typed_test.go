package toolseam

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type typedArgs struct {
	ID     string `json:"id"`
	Status string `json:"status" jsonschema:"enum=pending,enum=done"`
	Limit  int    `json:"limit,omitempty"`
}

func TestTypedHandlerDecodesValidArguments(t *testing.T) {
	var got typedArgs
	schema, h, err := TypedHandler(func(_ context.Context, a typedArgs, _ Invocation) (Result, error) {
		got = a
		return Result{Content: "ok"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(schema, `"required":["id","status"]`) {
		t.Fatalf("schema: %s", schema)
	}
	res, err := h(context.Background(), json.RawMessage(`{"id":"a","status":"done","limit":3}`), Invocation{})
	if err != nil || res.Content != "ok" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got != (typedArgs{ID: "a", Status: "done", Limit: 3}) {
		t.Fatalf("decoded %+v", got)
	}
}

func TestTypedHandlerNeverRunsOnInvalidArguments(t *testing.T) {
	ran := false
	_, h, err := TypedHandler(func(_ context.Context, _ typedArgs, _ Invocation) (Result, error) {
		ran = true
		return Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		``:                                    "id",
		`{"status":"done"}`:                   "id",
		`{"id":"a","status":"maybe"}`:        "/status",
		`{"id":"a","status":"done","x":1}`:   "x",
		`{"id":"a","status":"done","limit":"3"}`: "/limit",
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
