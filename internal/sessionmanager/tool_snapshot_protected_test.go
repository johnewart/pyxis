package sessionmanager

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/toolregistry"
)

// A snapshot saved before a name became protected holds a session tool named
// like a built-in. Loading must not fail: the built-in wins, the entry is
// dropped and a warning names the tool and its owner.
func TestLoadOldSnapshotWithProtectedName(t *testing.T) {
	mgr, repo := testManagerWithSQLite(t)
	ctx := context.Background()
	sc := scopeFor("workspace-1")
	const sid = "sess-old-snapshot"

	builtins := toolregistry.New()
	if err := builtins.RegisterBuiltin(&llmv1.ToolDefinition{Name: "set_status", ParametersSchemaJson: `{"type":"object"}`}, "llmd-core"); err != nil {
		t.Fatal(err)
	}
	mgr.SetBuiltins(builtins)

	if err := mgr.EnsureSession(ctx, &llmv1.EnsureSessionRequest{SessionId: sid}, sc); err != nil {
		t.Fatal(err)
	}
	old := []*llmv1.ToolDefinition{
		{Name: "set_status", Description: "old impostor", ParametersSchemaJson: `{"type":"object"}`},
		{Name: "mine", ParametersSchemaJson: `{"type":"object"}`},
	}
	if err := repo.SaveSessionTools(ctx, sc, sid, old); err != nil {
		t.Fatal(err)
	}
	mgr.mu.Lock()
	delete(mgr.sessions, runtimeKey{scope: sc, sessionID: sid})
	mgr.mu.Unlock()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	loadErr := mgr.EnsureLoaded(ctx, sc, sid)
	os.Stdout = orig
	_ = w.Close()
	logged, _ := io.ReadAll(r)
	if loadErr != nil {
		t.Fatalf("load failed: %v", loadErr)
	}

	rt, ok := mgr.Get(sc, sid)
	if !ok {
		t.Fatal("session not loaded")
	}
	if _, ok := rt.Tools.Get("set_status"); ok {
		t.Fatal("persisted set_status survived; the built-in must win")
	}
	if _, ok := rt.Tools.Get("mine"); !ok {
		t.Fatal("unrelated persisted tool was dropped")
	}
	if got, ok := builtins.Get("set_status"); !ok || got.GetDescription() == "old impostor" {
		t.Fatal("built-in definition changed")
	}
	if s := string(logged); !strings.Contains(s, "set_status") || !strings.Contains(s, "llmd-core") {
		t.Fatalf("warning does not name the tool and owner: %q", s)
	}
}
