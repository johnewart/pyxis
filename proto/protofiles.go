// Package pyxisproto carries the .proto files that a program declaring tool
// arguments as proto messages has to compile against, so it can get them from
// the pyxis module it already depends on: no registry, no copy kept in its
// repository, and always the version its go.mod pins.
//
// Most programs use the pyxis-protos command (cmd/pyxis-protos) from their
// build; see docs/tool-arguments.md.
package pyxisproto

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// files holds the exported .proto files, at the import paths a consumer's
// .proto uses (e.g. import "llmv1/tool_args.proto").
//
//go:embed llmv1/tool_args.proto
var files embed.FS

// Files returns the exported .proto files' import paths.
func Files() []string {
	var out []string
	_ = fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// Read returns the contents of one exported file, by import path.
func Read(path string) ([]byte, error) {
	return files.ReadFile(path)
}

// Export writes every exported file under dir at its import path (dir is then
// an include path: protoc -I dir, or a buf module directory). Existing files
// are overwritten; nothing else in dir is touched.
func Export(dir string) error {
	for _, p := range Files() {
		b, err := files.ReadFile(p)
		if err != nil {
			return fmt.Errorf("pyxisproto: read %s: %w", p, err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return fmt.Errorf("pyxisproto: %w", err)
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return fmt.Errorf("pyxisproto: write %s: %w", dst, err)
		}
	}
	return nil
}
