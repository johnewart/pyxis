package toolsurface

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const mergeImportSuffix = "internal/toolsurface/internal/merge"
const oldMergeImportSuffix = "internal/toolmerge"

// archAllow lists path prefixes (slash-separated, relative to the scanned
// root) that may build provider tool definitions. Keep it short.
var archAllow = []string{
	// The surface itself and its internal packages (merge).
	"internal/toolsurface/",
	// Backends map definitions to provider SDK types and build the
	// submit_result definition for their own wire format.
	"internal/llm/",
	// Generated protobuf code.
	"gen/",
	// Registry-time definitions of session tools, not offered to a provider
	// directly: they reach a provider only through the surface.
	"internal/toolexec/session_tools.go",
}

// clientToolsAllow lists the only non-surface files that may call
// Surface.ClientTools: the stateless Complete/Chat entrypoints, which forward
// caller-sent definitions that llmd never executes.
var clientToolsAllow = []string{
	"internal/server/server.go",
	// Test helper; test-only by the toolsurfacetest import check.
	"internal/toolsurface/toolsurfacetest/",
}

func clientToolsAllowed(rel string) bool {
	for _, p := range clientToolsAllow {
		if rel == p || strings.HasPrefix(rel, p) {
			return true
		}
	}
	return false
}

func archAllowed(rel string) bool {
	for _, p := range archAllow {
		if rel == p || strings.HasPrefix(rel, p) {
			return true
		}
	}
	return false
}

func isSel(e ast.Expr, name string) bool {
	if s, ok := e.(*ast.SelectorExpr); ok {
		return s.Sel.Name == name
	}
	return false
}

// isToolDefType reports whether t names llmv1.ToolDefinition, a pointer to it
// or a slice of either.
func isToolDefType(t ast.Expr) bool {
	switch v := t.(type) {
	case *ast.SelectorExpr:
		return v.Sel.Name == "ToolDefinition"
	case *ast.StarExpr:
		return isToolDefType(v.X)
	case *ast.ArrayType:
		return isToolDefType(v.Elt)
	}
	return false
}

func isDefinitionsCall(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	return isSel(c.Fun, "Definitions") || isSel(c.Fun, "ProviderDefinitions")
}

// archViolations scans non-test Go files under root and reports second
// assembly paths: building ToolDefinition values or ToolSet literals,
// appending to a ToolSet-derived slice, passing non-ToolSet tools to a chat
// method, or importing the merge package.
func archViolations(t *testing.T, root string) []string {
	t.Helper()
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if d.Name() == "testdata" || d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			// Nested modules cannot import internal packages.
			if _, serr := os.Stat(filepath.Join(path, "go.mod")); serr == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if archAllowed(rel) {
			return nil
		}
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if perr != nil {
			return perr
		}
		report := func(why string) {
			if (strings.HasPrefix(why, "calls ClientTools") || strings.HasPrefix(why, "builds a throwaway")) && clientToolsAllowed(rel) {
				return
			}
			bad = append(bad, rel+": "+why)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.HasSuffix(p, mergeImportSuffix) || strings.HasSuffix(p, oldMergeImportSuffix) {
				report("imports the merge package")
			}
			if strings.HasSuffix(p, "internal/toolsurface/toolsurfacetest") {
				report("imports toolsurfacetest from non-test code")
			}
		}
		derived := map[string]bool{} // identifiers assigned from a ToolSet read
		ast.Inspect(f, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.FuncDecl:
				// A function that returns tool definitions and is named
				// like an assembly step is a second assembly path.
				name := strings.ToLower(v.Name.Name)
				if v.Type.Results != nil && (strings.HasPrefix(name, "merged") || strings.HasPrefix(name, "offered") || strings.HasPrefix(name, "effective")) {
					for _, r := range v.Type.Results.List {
						if isToolDefType(r.Type) {
							report("assembles tool definitions outside the surface: " + v.Name.Name)
						}
					}
				}
			case *ast.AssignStmt:
				for i, r := range v.Rhs {
					if i < len(v.Lhs) && isDefinitionsCall(r) {
						if id, ok := v.Lhs[i].(*ast.Ident); ok {
							derived[id.Name] = true
						}
					}
				}
			case *ast.CompositeLit:
				if v.Type != nil && isToolDefType(v.Type) {
					report("constructs llmv1.ToolDefinition values")
				}
				// toolsurface.ToolSet{} (no tools) is allowed: its fields are
				// unexported, so a literal outside the package is always empty.
			case *ast.CallExpr:
				if isSel(v.Fun, "ClientTools") {
					report("calls ClientTools outside the allow-list")
				}
				if isSel(v.Fun, "New") && len(v.Args) == 1 {
					if cl, ok := v.Args[0].(*ast.CompositeLit); ok && len(cl.Elts) == 0 && isSel(cl.Type, "Deps") {
						report("builds a throwaway Surface with empty Deps")
					}
				}
				if id, ok := v.Fun.(*ast.Ident); ok && id.Name == "append" && len(v.Args) > 0 {
					if a, ok := v.Args[0].(*ast.Ident); (ok && derived[a.Name]) || isDefinitionsCall(v.Args[0]) {
						report("appends to a ToolSet-derived slice")
					}
				}
				if s, ok := v.Fun.(*ast.SelectorExpr); ok && len(v.Args) >= 4 &&
					(s.Sel.Name == "Chat" || s.Sel.Name == "Generate" || s.Sel.Name == "ChatStream") {
					arg := v.Args[3]
					if cl, ok := arg.(*ast.CompositeLit); (ok && cl.Type != nil) || isDefinitionsCall(arg) {
						report("passes tools not from a ToolSet to a backend chat method")
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(bad)
	return bad
}

// TestArchitectureSingleToolAssembly: no package outside toolsurface builds or
// extends a provider tool set, or imports the merge package.
func TestArchitectureSingleToolAssembly(t *testing.T) {
	if bad := archViolations(t, filepath.Join("..", "..")); len(bad) > 0 {
		t.Fatalf("second tool assembly paths: %v", bad)
	}
}

// TestArchitectureFlagsSecondAssemblyFixture: the check reports the fixture
// package that holds a deliberately added second assembly, and a temp package
// importing merge.
func TestArchitectureFlagsSecondAssemblyFixture(t *testing.T) {
	bad := archViolations(t, filepath.Join("testdata", "secondassembly"))
	want := []string{
		"constructs llmv1.ToolDefinition values",
		"appends to a ToolSet-derived slice",
		"passes tools not from a ToolSet to a backend chat method",
		"imports the merge package",
		"calls ClientTools outside the allow-list",
		"builds a throwaway Surface with empty Deps",
	}
	joined := strings.Join(bad, "\n")
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Errorf("fixture not flagged for %q; got %v", w, bad)
		}
	}

	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture", "second.go")
	if err := os.MkdirAll(filepath.Dir(fixture), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package fixture\n\nimport _ \"github.com/johnewart/pyxis/" + mergeImportSuffix + "\"\n"
	if err := os.WriteFile(fixture, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if bad := archViolations(t, dir); len(bad) != 1 {
		t.Fatalf("temp fixture not flagged: %v", bad)
	}
}
