package toolexec

import "testing"

// Schemas captured from the proto-generated definitions before the session
// tools moved to Go structs. They must not change by a byte.
var goldenSessionToolSchemas = map[string]string{
	"add_todo":          `{"additionalProperties":false,"properties":{"description":{"description":"What the todo is.","type":"string"}},"required":["description"],"type":"object"}`,
	"ask_user":          `{"additionalProperties":false,"properties":{"accepted_mime_types":{"items":{"type":"string"},"type":"array"},"allow_additional_text":{"type":"boolean"},"allow_multiple":{"type":"boolean"},"choices":{"description":"Plain option labels. Ignored when options is given.","items":{"type":"string"},"type":"array"},"options":{"description":"Choice options with explanations (type=choice). Takes precedence over choices.","items":{"additionalProperties":false,"properties":{"description":{"description":"One line: what happens if the user picks this.","type":"string"},"label":{"description":"Short option label; this is what the answer reports as selected.","type":"string"},"recommendation":{"description":"Set on at most ONE option: a one-line reason you recommend it. Marks the option as recommended.","type":"string"}},"required":["label"],"type":"object"},"type":"array"},"text":{"description":"One or two sentences framing the question. Put per-option detail in options[].description.","type":"string"},"title":{"type":"string"},"type":{"enum":["text","choice","file"],"type":"string"}},"required":["title","type"],"type":"object"}`,
	"list_todos":        `{"additionalProperties":false,"properties":{},"type":"object"}`,
	"set_session_title": `{"additionalProperties":false,"properties":{"title":{"description":"The session's new title.","type":"string"}},"required":["title"],"type":"object"}`,
	"set_status":        `{"additionalProperties":false,"properties":{"description":{"description":"The status headline, e.g. \"Looking for a fish...\".","type":"string"}},"required":["description"],"type":"object"}`,
	"update_todo":       `{"additionalProperties":false,"properties":{"id":{"description":"The todo's id, from add_todo or list_todos.","type":"string"},"status":{"description":"The new status.","enum":["pending","in_progress","completed"],"type":"string"}},"required":["id","status"],"type":"object"}`,
}

func TestSessionToolSchemasUnchanged(t *testing.T) {
	reg, _, _ := newSessionToolsHarness(t)
	seen := 0
	for _, d := range reg.Snapshot() {
		want, ok := goldenSessionToolSchemas[d.GetName()]
		if !ok {
			continue
		}
		seen++
		if got := d.GetParametersSchemaJson(); got != want {
			t.Errorf("%s schema changed:\n got: %s\nwant: %s", d.GetName(), got, want)
		}
	}
	if seen != len(goldenSessionToolSchemas) {
		t.Errorf("found %d of %d session tools", seen, len(goldenSessionToolSchemas))
	}
}
