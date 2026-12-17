package pyxisproto

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
)

// The exported import path must be the path the generated Go code registered
// the file under, or a consumer's generated code would refer to a file the
// linked pyxis does not have.
func TestExportedPathsMatchGeneratedCode(t *testing.T) {
	want := llmv1.File_llmv1_tool_args_proto.Path()
	if got := Files(); len(got) != 1 || got[0] != want {
		t.Fatalf("Files() = %v, want [%s]", got, want)
	}
}

func TestExportWritesTheFilesAtTheirImportPaths(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "llmv1", "tool_args.proto")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Export(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range Files() {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		want, err := Read(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) || !bytes.Contains(got, []byte("extend google.protobuf.FieldOptions")) {
			t.Errorf("%s: exported contents differ from the embedded file", p)
		}
	}
}
