package toolseam

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

func TestTypedHandlerDecodesValidArguments(t *testing.T) {
	var got *llmv1.UpdateTodoArgs
	am, h, err := TypedHandler(func(_ context.Context, a *llmv1.UpdateTodoArgs, _ Invocation) (Result, error) {
		got = a
		return Result{Content: "ok"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if am.GetMessageName() != "llm.v1.UpdateTodoArgs" || len(am.GetFileDescriptorSet()) == 0 {
		t.Fatalf("arguments message: %v", am)
	}
	res, err := h(context.Background(), json.RawMessage(`{"id":"a","status":"completed"}`), Invocation{})
	if err != nil || res.Content != "ok" {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got.GetId() != "a" || got.GetStatus() != llmv1.TodoStatusArg_TODO_STATUS_ARG_COMPLETED {
		t.Fatalf("decoded %v", got)
	}
}

func TestTypedHandlerNeverRunsOnInvalidArguments(t *testing.T) {
	ran := false
	_, h, err := TypedHandler(func(_ context.Context, _ *llmv1.UpdateTodoArgs, _ Invocation) (Result, error) {
		ran = true
		return Result{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		``:                                       "id",
		`{"status":"completed"}`:                 "id",
		`{"id":"a","status":"maybe"}`:           "/status",
		`{"id":"a","status":"pending","x":1}`:   "x",
		`{"id":3,"status":"pending"}`:            "/id",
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
