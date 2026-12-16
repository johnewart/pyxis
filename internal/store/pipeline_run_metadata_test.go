package store

import (
	"context"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

// TestPipelineRunsOldSchemaWithoutMetadata starts from llmd_pipeline_runs as it
// was before metadata_json existed, with a row in it, and checks AutoMigrate
// adds the column and the old row still loads with empty metadata.
func TestPipelineRunsOldSchemaWithoutMetadata(t *testing.T) {
	ctx := context.Background()
	db := NewTestSQLite(t)
	m := db.Migrator()
	if err := m.DropColumn(&PipelineRunRow{}, "metadata_json"); err != nil {
		t.Fatalf("put table back in its previous shape: %v", err)
	}
	if m.HasColumn(&PipelineRunRow{}, "metadata_json") {
		t.Fatal("metadata_json still present after drop")
	}
	if err := db.Exec(`INSERT INTO llmd_pipeline_runs
		(id, tenant_id, scope_id, pipeline_name, definition_json, input_json, output_json, status, current_step, failure_reason, session_id, created_at, updated_at)
		VALUES ('old1', 't1', '', 'p', '{"steps":[{"name":"a","prompt":"x"}]}', '', '', 'running', 0, '', '', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatalf("insert old-shape row: %v", err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("migrate old-shape database: %v", err)
	}
	if !m.HasColumn(&PipelineRunRow{}, "metadata_json") {
		t.Fatal("AutoMigrate did not add metadata_json")
	}
	row, err := NewPipelineRunRepo(db).GetRun(ctx, serverutil.Scope{TenantID: "t1"}, "old1")
	if err != nil {
		t.Fatalf("load old row: %v", err)
	}
	if row.MetadataJSON != "" {
		t.Fatalf("MetadataJSON = %q, want empty", row.MetadataJSON)
	}
}
