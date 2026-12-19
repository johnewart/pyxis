package toolexec

// Arguments of the built-in session tools. Each tool's JSON Schema is
// generated from its struct (toolschema.ForStruct); the schemas are pinned by
// TestSessionToolSchemasUnchanged.

type addTodoArgs struct {
	Description string `json:"description" tool:"required" desc:"What the todo is."`
}

type updateTodoArgs struct {
	ID     string `json:"id" tool:"required" desc:"The todo's id, from add_todo or list_todos."`
	Status string `json:"status" tool:"required" desc:"The new status." enum:"pending,in_progress,completed"`
}

type listTodosArgs struct{}

type setStatusArgs struct {
	Description string `json:"description" tool:"required" desc:"The status headline, e.g. \"Looking for a fish...\"."`
}

type setSessionTitleArgs struct {
	Title string `json:"title" tool:"required" desc:"The session's new title."`
}

type askUserOptionArgs struct {
	Label          string `json:"label" tool:"required" desc:"Short option label; this is what the answer reports as selected."`
	Description    string `json:"description" desc:"One line: what happens if the user picks this."`
	Recommendation string `json:"recommendation" desc:"Set on at most ONE option: a one-line reason you recommend it. Marks the option as recommended."`
}

type askUserArgs struct {
	Title               string              `json:"title" tool:"required"`
	Text                string              `json:"text" desc:"One or two sentences framing the question. Put per-option detail in options[].description."`
	Type                string              `json:"type" tool:"required" enum:"text,choice,file"`
	Choices             []string            `json:"choices" desc:"Plain option labels. Ignored when options is given."`
	Options             []askUserOptionArgs `json:"options" desc:"Choice options with explanations (type=choice). Takes precedence over choices."`
	AllowMultiple       bool                `json:"allow_multiple"`
	AllowAdditionalText bool                `json:"allow_additional_text"`
	AcceptedMimeTypes   []string            `json:"accepted_mime_types"`
}
