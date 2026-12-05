// Package secondassembly is a fixture, ignored by go build (testdata). It
// deliberately adds a second tool assembly path that the architecture test
// must report.
package secondassembly

import (
	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
	_ "github.com/johnewart/pyxis/internal/toolsurface/internal/merge"
)

type backend interface {
	Chat(ctx any, msgs any, opt any, tools any) error
}

func Assemble(set toolsurface.ToolSet, b backend) {
	defs := set.Definitions()
	defs = append(defs, &llmv1.ToolDefinition{Name: "sneaky"})
	_ = b.Chat(nil, nil, nil, []*llmv1.ToolDefinition{{Name: "x"}})
	_ = defs
	_ = toolsurface.New(toolsurface.Deps{}).ClientTools(defs)
}
