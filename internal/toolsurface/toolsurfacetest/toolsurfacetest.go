// Package toolsurfacetest builds ToolSets for test stubs through the real
// surface (Surface.ClientTools). Never import it from production code.
package toolsurfacetest

import (
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/toolsurface"
)

// Set returns a ToolSet holding defs, as checked by the surface.
func Set(tb testing.TB, defs ...*llmv1.ToolDefinition) toolsurface.ToolSet {
	tb.Helper()
	return toolsurface.New(toolsurface.Deps{}).ClientTools(defs)
}

// Named returns a ToolSet of bare tools with the given names.
func Named(tb testing.TB, names ...string) toolsurface.ToolSet {
	tb.Helper()
	defs := make([]*llmv1.ToolDefinition, 0, len(names))
	for _, n := range names {
		defs = append(defs, &llmv1.ToolDefinition{Name: n})
	}
	return toolsurface.New(toolsurface.Deps{}).ClientTools(defs)
}
