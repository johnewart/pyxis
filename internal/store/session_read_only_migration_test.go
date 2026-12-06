package store

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

func TestMigrate_OldSchemaSessionsDefaultNotReadOnly(t *testing.T) {
	db := NewTestSQLite(t)
	repo := NewSessionRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "ws-ro-old"}
	if err := repo.CreateSessionRowIfMissing(ctx, sc, "old-sess"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := db.Migrator().DropColumn(&SessionRow{}, "read_only"); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	if db.Migrator().HasColumn(&SessionRow{}, "read_only") {
		t.Fatal("old-schema setup failed: column still present")
	}
	if err := db.Exec("DELETE FROM llmd_schema_migrations").Error; err != nil {
		t.Fatalf("clear migrations: %v", err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	row, err := repo.GetSession(ctx, sc, "old-sess")
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if row.ReadOnly {
		t.Fatal("ReadOnly = true after migration, want false")
	}
}
