package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolseam"
)

// The session tools' arguments are Go structs; their schemas are generated.
// These pin the generated schemas to what the hand-written strings used to
// say (property names, required fields, enums), so a struct change that would
// change what models are told shows up here.
func TestSessionToolSchemasAreGeneratedFromInputStructs(t *testing.T) {
	deps := SessionToolsDeps{}
	cases := []struct {
		name     string
		build    typedBuilder
		props    []string
		required []string
		enums    map[string][]any
	}{
		{ToolAddTodo, typed(addTodoHandler(deps)), []string{"description"}, []string{"description"}, nil},
		{ToolUpdateTodo, typed(updateTodoHandler(deps)), []string{"id", "status"}, []string{"id", "status"},
			map[string][]any{"status": {"pending", "in_progress", "completed"}}},
		{ToolListTodos, typed(listTodosHandler(deps)), nil, nil, nil},
		{ToolSetStatus, typed(setStatusHandler(deps)), []string{"description"}, []string{"description"}, nil},
		{ToolSetSessionTitle, typed(setSessionTitleHandler(deps)), []string{"title"}, []string{"title"}, nil},
		{ToolAskUser, typed(askUserHandler(deps)),
			[]string{"accepted_mime_types", "allow_additional_text", "allow_multiple", "choices", "options", "text", "title", "type"},
			[]string{"title", "type"},
			map[string][]any{"type": {"text", "choice", "file"}}},
	}
	for _, c := range cases {
		def, _, err := c.build(&llmv1.ToolDefinition{Name: c.name})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var s struct {
			Type                 string                    `json:"type"`
			Properties           map[string]map[string]any `json:"properties"`
			Required             []string                  `json:"required"`
			AdditionalProperties *bool                     `json:"additionalProperties"`
		}
		if err := json.Unmarshal([]byte(def.GetParametersSchemaJson()), &s); err != nil {
			t.Fatalf("%s schema: %v", c.name, err)
		}
		var props []string
		for p := range s.Properties {
			props = append(props, p)
		}
		slices.Sort(props)
		req := slices.Clone(s.Required)
		slices.Sort(req)
		wantReq := slices.Clone(c.required)
		slices.Sort(wantReq)
		if s.Type != "object" || !slices.Equal(props, c.props) || !slices.Equal(req, wantReq) {
			t.Errorf("%s: props=%v required=%v, want props=%v required=%v (%s)", c.name, props, s.Required, c.props, c.required, def.GetParametersSchemaJson())
		}
		if s.AdditionalProperties == nil || *s.AdditionalProperties {
			t.Errorf("%s: schema must not allow extra fields", c.name)
		}
		for field, want := range c.enums {
			got, _ := s.Properties[field]["enum"].([]any)
			if !slices.Equal(got, want) {
				t.Errorf("%s.%s enum = %v, want %v", c.name, field, got, want)
			}
		}
	}
}

// Invalid arguments are rejected before the handler runs: these calls would
// fail on the missing session first if the handler were reached.
func TestSessionToolsRejectInvalidArgumentsBeforeRunning(t *testing.T) {
	deps := SessionToolsDeps{}
	for name, call := range map[string]struct {
		build typedBuilder
		args  string
	}{
		"update_todo bad status": {typed(updateTodoHandler(deps)), `{"id":"t1","status":"done"}`},
		"update_todo no id":      {typed(updateTodoHandler(deps)), `{"status":"completed"}`},
		"ask_user bad type":      {typed(askUserHandler(deps)), `{"title":"Q","type":"radio"}`},
		"ask_user unknown field": {typed(askUserHandler(deps)), `{"title":"Q","type":"text","question":"?"}`},
		"set_status missing":     {typed(setStatusHandler(deps)), `{}`},
	} {
		_, h, err := call.build(&llmv1.ToolDefinition{Name: name})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = h(context.Background(), json.RawMessage(call.args), Invocation{})
		if !errors.Is(err, toolseam.ErrInvalidArguments) {
			t.Errorf("%s: want ErrInvalidArguments, got %v", name, err)
		}
	}
}
