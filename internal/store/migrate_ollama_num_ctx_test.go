package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

// A database from before Ollama's num_ctx has no such column. AutoMigrate must
// add it, keep the existing provider row (num_ctx reads as 0, Ollama's
// default), and the column must then round-trip.
func TestAutoMigrate_AddsOllamaNumCtxColumn(t *testing.T) {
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
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1"}
	repo := NewLlmProviderRepo(db)
	if err := repo.UpsertOllama(ctx, sc, "local", LlmProviderOllamaRow{BaseURL: "http://127.0.0.1:11434", DefaultModel: "qwen3:14b"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropColumn(&LlmProviderOllamaRow{}, "num_ctx"); err != nil {
		t.Fatalf("recreate old schema: %v", err)
	}

	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	if !db.Migrator().HasColumn(&LlmProviderOllamaRow{}, "num_ctx") {
		t.Fatal("num_ctx column missing after migrate")
	}
	cfg, err := repo.Get(ctx, sc, "local")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ollama == nil || cfg.Ollama.DefaultModel != "qwen3:14b" || cfg.Ollama.NumCtx != 0 {
		t.Fatalf("existing row after migrate = %+v", cfg.Ollama)
	}

	if err := repo.UpsertOllama(ctx, sc, "local", LlmProviderOllamaRow{BaseURL: "http://127.0.0.1:11434", DefaultModel: "qwen3:14b", NumCtx: 16384}); err != nil {
		t.Fatal(err)
	}
	cfg, err = repo.Get(ctx, sc, "local")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Ollama.NumCtx != 16384 {
		t.Fatalf("num_ctx = %d, want 16384", cfg.Ollama.NumCtx)
	}
}
