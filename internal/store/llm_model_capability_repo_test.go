package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/johnewart/pyxis/internal/serverutil"
)

func TestModelCapabilityRepo_UserAndLearned(t *testing.T) {
	ctx := context.Background()
	repo := NewLlmModelCapabilityRepo(NewTestSQLite(t))
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "s1"}

	if _, ok, err := repo.Get(ctx, sc, "p", "m"); err != nil || ok {
		t.Fatalf("empty Get = ok %v, err %v", ok, err)
	}
	if err := repo.MarkLearnedNoImageInput(ctx, sc, "p", "m"); err != nil {
		t.Fatal(err)
	}
	c, ok, err := repo.Get(ctx, sc, "p", "m")
	if err != nil || !ok || c.ImageInput != ImageInputNo || c.ImageInputSource != CapabilitySourceLearned {
		t.Fatalf("learned = %+v ok=%v err=%v", c, ok, err)
	}
	// A user setting replaces a learned one.
	if err := repo.SetImageInput(ctx, sc, "p", "m", ImageInputYes); err != nil {
		t.Fatal(err)
	}
	// ...and learning never replaces a user setting.
	if err := repo.MarkLearnedNoImageInput(ctx, sc, "p", "m"); err != nil {
		t.Fatal(err)
	}
	c, _, _ = repo.Get(ctx, sc, "p", "m")
	if c.ImageInput != ImageInputYes || c.ImageInputSource != CapabilitySourceUser {
		t.Fatalf("user override lost: %+v", c)
	}
	if err := repo.SetImageInput(ctx, sc, "p", "m", "maybe"); err == nil {
		t.Fatal("invalid value accepted")
	}

	// Exact scope: another scope or tenant sees nothing.
	for _, other := range []serverutil.Scope{{TenantID: "t1", ScopeID: "s2"}, {TenantID: "t2", ScopeID: "s1"}} {
		if _, ok, _ := repo.Get(ctx, other, "p", "m"); ok {
			t.Fatalf("override visible from %+v", other)
		}
	}

	list, err := repo.List(ctx, sc, "p")
	if err != nil || len(list) != 1 || list["m"].ImageInput != ImageInputYes {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if err := repo.ClearImageInput(ctx, sc, "p", "m"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := repo.Get(ctx, sc, "p", "m"); ok {
		t.Fatal("override survived Clear")
	}
	_ = repo.SetImageInput(ctx, sc, "p", "a", ImageInputNo)
	_ = repo.SetImageInput(ctx, sc, "q", "a", ImageInputNo)
	if err := repo.DeleteProvider(ctx, sc, "p"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := repo.Get(ctx, sc, "p", "a"); ok {
		t.Fatal("DeleteProvider left a row")
	}
	if _, ok, _ := repo.Get(ctx, sc, "q", "a"); !ok {
		t.Fatal("DeleteProvider removed another provider's row")
	}
}

// A database from before model capabilities has no capabilities table.
// AutoMigrate must add it and keep the provider model cache.
func TestAutoMigrate_AddsModelCapabilitiesTable(t *testing.T) {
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
		t.Fatalf("schema: %v", err)
	}
	if err := db.Exec("DROP TABLE llmd_llm_model_capabilities").Error; err != nil {
		t.Fatalf("drop: %v", err)
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1"}
	if err := NewLlmProviderModelRepo(db).Replace(ctx, sc, "p", []ProviderModel{{ModelKey: "m"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	if !db.Migrator().HasTable("llmd_llm_model_capabilities") {
		t.Fatal("capabilities table missing after migrate")
	}
	if models, err := NewLlmProviderModelRepo(db).List(ctx, sc, "p"); err != nil || len(models) != 1 {
		t.Fatalf("model cache after migrate = %v, %v", models, err)
	}
	if err := NewLlmModelCapabilityRepo(db).SetImageInput(ctx, sc, "p", "m", ImageInputNo); err != nil {
		t.Fatalf("write after migrate: %v", err)
	}
}
