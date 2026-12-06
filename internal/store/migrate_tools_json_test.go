package store

import (
	"context"
	"testing"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/protobuf/encoding/protojson"
)

// TestMigrateToolsJSONToToolRecords starts from a database whose llmd_sessions
// still has the tools_json column with data, runs AutoMigrate, and checks the
// column is gone and the tools load from the tool records unchanged.
func TestMigrateToolsJSONToToolRecords(t *testing.T) {
	ctx := context.Background()
	db := NewTestSQLite(t)
	sc := serverutil.Scope{TenantID: "tenant-1", ScopeID: "project-1"}
	repo := NewSessionRepo(db)

	if err := repo.EnsureSessionRow(ctx, SessionRow{TenantID: sc.TenantID, ScopeID: sc.ScopeID, SessionID: "sess-old"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnsureSessionRow(ctx, SessionRow{TenantID: sc.TenantID, ScopeID: sc.ScopeID, SessionID: "sess-none"}); err != nil {
		t.Fatal(err)
	}
	defs := []*llmv1.ToolDefinition{
		{Name: "alpha", Description: "first", ParametersSchemaJson: `{"type":"object"}`},
		{Name: "beta", Description: "second"},
	}
	raw := "["
	for i, d := range defs {
		b, err := protojson.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			raw += ","
		}
		raw += string(b)
	}
	raw += "]"

	// Put the schema back in its old shape: tools_json present, migration unrecorded.
	if err := db.Exec("ALTER TABLE llmd_sessions ADD COLUMN \"tools_json\" text").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE llmd_sessions SET tools_json = ? WHERE session_id = 'sess-old'`, raw).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`DELETE FROM llmd_schema_migrations WHERE version = ?`, schemaMigrationToolsJSONToToolRecords).Error; err != nil {
		t.Fatal(err)
	}

	if err := AutoMigrate(db); err != nil {
		t.Fatalf("migrate old-schema database: %v", err)
	}
	if db.Migrator().HasColumn(&SessionRow{}, "tools_json") {
		t.Fatal("tools_json column still present after migrate")
	}
	got, err := repo.LoadSessionTools(ctx, sc, "sess-old")
	if err != nil {
		t.Fatal(err)
	}
	if !sameToolSet(got, defs) {
		t.Fatalf("tools after migrate = %v, want %v", got, defs)
	}
	if none, err := repo.LoadSessionTools(ctx, sc, "sess-none"); err != nil || len(none) != 0 {
		t.Fatalf("session without tools: %v, %v", none, err)
	}
	// Rerun is a no-op.
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("rerun migrate: %v", err)
	}
}
