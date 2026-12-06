package store

import (
	"context"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/protobuf/proto"
)

func sameToolSet(a, b []*llmv1.ToolDefinition) bool {
	if len(a) != len(b) {
		return false
	}
	used := make([]bool, len(b))
	for _, x := range a {
		found := false
		for i, y := range b {
			if !used[i] && proto.Equal(x, y) {
				used[i], found = true, true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestSessionRepo_SaveLoadSessionTools(t *testing.T) {
	db := newToolRecordTestDB(t)
	repo := NewSessionRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s"}
	defs := testToolDefs()
	if err := repo.SaveSessionTools(ctx, sc, "sess", defs); err != nil {
		t.Fatal(err)
	}
	got, err := repo.LoadSessionTools(ctx, sc, "sess")
	if err != nil || !sameToolSet(got, defs) {
		t.Fatalf("load = %v, %v; want %v", got, err, defs)
	}
	next := []*llmv1.ToolDefinition{{Name: "c", Description: "third"}}
	if err := repo.SaveSessionTools(ctx, sc, "sess", next); err != nil {
		t.Fatal(err)
	}
	got, err = repo.LoadSessionTools(ctx, sc, "sess")
	if err != nil || !sameToolSet(got, next) {
		t.Fatalf("after replace = %v, %v; want %v", got, err, next)
	}
	other, err := repo.LoadSessionTools(ctx, serverutil.Scope{TenantID: "t2", ScopeID: "s"}, "sess")
	if err != nil || len(other) != 0 {
		t.Fatalf("other tenant = %v, %v; want none", other, err)
	}
}
