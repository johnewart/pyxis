package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func newToolRecordTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "llmd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(CoreModels...); err != nil {
		t.Fatal(err)
	}
	return db
}

func toolRecordCount(t *testing.T, db *gorm.DB, model any) int64 {
	t.Helper()
	var n int64
	if err := db.Model(model).Count(&n).Error; err != nil {
		t.Fatal(err)
	}
	return n
}

func testToolDefs() []*llmv1.ToolDefinition {
	return []*llmv1.ToolDefinition{
		{Name: "a", Description: "first", ParametersSchemaJson: `{"type":"object"}`},
		{Name: "b", Description: "second"},
	}
}

func TestToolRecordRepo_PutIdempotent(t *testing.T) {
	db := newToolRecordTestDB(t)
	repo := NewToolRecordRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s"}
	defs := testToolDefs()
	h1, err := repo.PutToolSet(ctx, sc, defs)
	if err != nil {
		t.Fatal(err)
	}
	h2, err := repo.PutToolSet(ctx, sc, defs)
	if err != nil || h1 != h2 {
		t.Fatalf("second put = %q, %v; want %q", h2, err, h1)
	}
	h3, err := repo.PutToolSet(ctx, sc, []*llmv1.ToolDefinition{defs[1], defs[0]})
	if err != nil || h3 != h1 {
		t.Fatalf("reordered put = %q, %v; want %q", h3, err, h1)
	}
	if n := toolRecordCount(t, db, &ToolSetRow{}); n != 1 {
		t.Fatalf("set rows = %d; want 1", n)
	}
	if n := toolRecordCount(t, db, &ToolDefinitionRow{}); n != 2 {
		t.Fatalf("definition rows = %d; want 2", n)
	}
	got, err := repo.GetToolSet(ctx, sc, h1)
	if err != nil || len(got) != 2 {
		t.Fatalf("get = %d, %v", len(got), err)
	}
	for _, d := range defs {
		found := false
		for _, g := range got {
			if proto.Equal(d, g) {
				found = true
			}
		}
		if !found {
			t.Fatalf("definition %q did not round-trip", d.GetName())
		}
	}
	var row ToolDefinitionRow
	if err := db.First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(row.Bytes, &llmv1.ToolDefinition{}); err != nil {
		t.Fatalf("stored bytes are not protobuf: %v", err)
	}
}

func TestToolRecordRepo_TenantIsolation(t *testing.T) {
	db := newToolRecordTestDB(t)
	repo := NewToolRecordRepo(db)
	ctx := context.Background()
	a := serverutil.Scope{TenantID: "t1"}
	b := serverutil.Scope{TenantID: "t2"}
	ha, err := repo.PutToolSet(ctx, a, testToolDefs())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetToolSet(ctx, b, ha); !errors.Is(err, ErrToolSetNotFound) {
		t.Fatalf("other tenant get err = %v; want not found", err)
	}
	hb, err := repo.PutToolSet(ctx, b, testToolDefs())
	if err != nil || hb != ha {
		t.Fatalf("tenant b put = %q, %v", hb, err)
	}
	if n := toolRecordCount(t, db, &ToolSetRow{}); n != 2 {
		t.Fatalf("set rows = %d; want 2", n)
	}
	if n := toolRecordCount(t, db, &ToolDefinitionRow{}); n != 4 {
		t.Fatalf("definition rows = %d; want 4", n)
	}
	if _, err := repo.GetToolSet(ctx, b, ha); err != nil {
		t.Fatal(err)
	}
}

func TestToolRecordRepo_CallRecordRoundTrip(t *testing.T) {
	db := newToolRecordTestDB(t)
	repo := NewToolRecordRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1"}
	defs := testToolDefs()
	reg, err := repo.PutToolSet(ctx, sc, defs)
	if err != nil {
		t.Fatal(err)
	}
	off, err := repo.PutToolSet(ctx, sc, defs[:1])
	if err != nil {
		t.Fatal(err)
	}
	sets := toolRecordCount(t, db, &ToolSetRow{})
	defsN := toolRecordCount(t, db, &ToolDefinitionRow{})
	for i := int64(1); i <= 20; i++ {
		if err := repo.PutCallRecord(ctx, sc, "s1", i, reg, off); err != nil {
			t.Fatal(err)
		}
	}
	if toolRecordCount(t, db, &ToolSetRow{}) != sets || toolRecordCount(t, db, &ToolDefinitionRow{}) != defsN {
		t.Fatal("call records added definition or set rows")
	}
	if n := toolRecordCount(t, db, &ToolCallRecordRow{}); n != 20 {
		t.Fatalf("call records = %d; want 20", n)
	}
	gr, goff, err := repo.GetCallRecord(ctx, sc, "s1", 7)
	if err != nil || gr != reg || goff != off {
		t.Fatalf("get = %q, %q, %v", gr, goff, err)
	}
	for _, h := range []string{gr, goff} {
		if _, err := repo.GetToolSet(ctx, sc, h); err != nil {
			t.Fatalf("hash %s does not resolve: %v", h, err)
		}
	}
	if _, _, err := repo.GetCallRecord(ctx, serverutil.Scope{TenantID: "t2"}, "s1", 7); !errors.Is(err, ErrToolRecordNotFound) {
		t.Fatalf("other tenant err = %v", err)
	}
}
