package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

// A database from before webhook credentials has no such table. AutoMigrate
// must add it and keep existing session rows.
func TestAutoMigrate_AddsWebhookCredentialTable(t *testing.T) {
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
	if err := db.Exec("DROP TABLE llmd_webhook_credentials").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(ctx, sc, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	if !db.Migrator().HasTable("llmd_webhook_credentials") {
		t.Fatal("webhook credentials table missing after migrate")
	}
	var sessions int64
	if err := db.Model(&SessionRow{}).Where("tenant_id = ? AND session_id = ?", "t1", "s1").Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("session row count = %d, %v; want 1", sessions, err)
	}
	repo := NewWebhookCredentialRepo(db)
	ref, err := repo.Create(ctx, "t1", "hook", "s")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := repo.Get(ctx, "t1", ref); err != nil || got.Secret != "s" {
		t.Fatalf("get = %+v, %v", got, err)
	}
}

// A database from before pipeline runs has no run tables. AutoMigrate must add
// them, keep existing rows, and the repo must then work with tenant isolation.
func TestAutoMigrate_AddsPipelineRunTables(t *testing.T) {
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
	for _, tbl := range []string{"llmd_pipeline_step_attempts", "llmd_pipeline_runs"} {
		if err := db.Exec("DROP TABLE " + tbl).Error; err != nil {
			t.Fatalf("drop %s: %v", tbl, err)
		}
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(ctx, sc, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	for _, tbl := range []string{"llmd_pipeline_runs", "llmd_pipeline_step_attempts"} {
		if !db.Migrator().HasTable(tbl) {
			t.Fatalf("table %s missing after migrate", tbl)
		}
	}
	var sessions int64
	if err := db.Model(&SessionRow{}).Where("tenant_id = ? AND session_id = ?", "t1", "s1").Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("session row count = %d, %v; want 1", sessions, err)
	}

	repo := NewPipelineRunRepo(db)
	other := serverutil.Scope{TenantID: "t2", ScopeID: "sub"}
	if err := repo.CreateRun(ctx, sc, &PipelineRunRow{ID: "r1", DefinitionJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateAttempt(ctx, sc, &PipelineStepAttemptRow{ID: "a1", RunID: "r1", Attempt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetRun(ctx, other, "r1"); !errors.Is(err, ErrPipelineRunNotFound) {
		t.Fatalf("other tenant GetRun err = %v; want not found", err)
	}
	if rows, err := repo.ListRuns(ctx, other); err != nil || len(rows) != 0 {
		t.Fatalf("other tenant ListRuns = %d, %v", len(rows), err)
	}
	if err := repo.CreateAttempt(ctx, other, &PipelineStepAttemptRow{ID: "a2", RunID: "r1"}); err == nil {
		t.Fatal("other tenant created attempt on foreign run")
	}
	run, err := repo.GetRun(ctx, sc, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if un, err := repo.ListUnfinishedRuns(ctx); err != nil || len(un) != 1 {
		t.Fatalf("unfinished = %d, %v; want 1", len(un), err)
	}
	run.Status = PipelineRunSucceeded
	run.CurrentStep = 1
	if err := repo.UpdateRun(ctx, sc, run); err != nil {
		t.Fatal(err)
	}
	if un, err := repo.ListUnfinishedRuns(ctx); err != nil || len(un) != 0 {
		t.Fatalf("unfinished after finish = %d, %v; want 0", len(un), err)
	}
	if got, _ := repo.GetRun(ctx, sc, "r1"); got == nil || got.Status != PipelineRunSucceeded || got.DefinitionJSON != "{}" {
		t.Fatalf("run after update = %+v", got)
	}
	atts, err := repo.ListAttempts(ctx, sc, "r1")
	if err != nil || len(atts) != 1 {
		t.Fatalf("attempts = %d, %v", len(atts), err)
	}
	atts[0].OutputJSON = `{"x":1}`
	if err := repo.UpdateAttempt(ctx, sc, &atts[0]); err != nil {
		t.Fatal(err)
	}
}

// A database from before tool records has no such tables. AutoMigrate must add
// them and keep existing rows.
func TestAutoMigrate_AddsToolRecordTables(t *testing.T) {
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
	tbls := []string{"llmd_tool_definitions", "llmd_tool_sets", "llmd_tool_call_records"}
	for _, tbl := range tbls {
		if err := db.Exec("DROP TABLE " + tbl).Error; err != nil {
			t.Fatalf("drop %s: %v", tbl, err)
		}
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(ctx, sc, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	for _, tbl := range tbls {
		if !db.Migrator().HasTable(tbl) {
			t.Fatalf("table %s missing after migrate", tbl)
		}
	}
	var sessions int64
	if err := db.Model(&SessionRow{}).Where("tenant_id = ? AND session_id = ?", "t1", "s1").Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("session row count = %d, %v; want 1", sessions, err)
	}
}

// A database from before the session-to-tool-set link has no
// llmd_session_tool_sets table. AutoMigrate must add it and keep existing rows.
func TestAutoMigrate_AddsSessionToolSetsTable(t *testing.T) {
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
	if err := db.Exec("DROP TABLE llmd_session_tool_sets").Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(ctx, sc, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	if !db.Migrator().HasTable("llmd_session_tool_sets") {
		t.Fatal("llmd_session_tool_sets missing after migrate")
	}
	var sessions int64
	if err := db.Model(&SessionRow{}).Where("tenant_id = ? AND session_id = ?", "t1", "s1").Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("session row count = %d, %v; want 1", sessions, err)
	}
	if got, err := NewSessionRepo(db).LoadSessionTools(ctx, sc, "s1"); err != nil || len(got) != 0 {
		t.Fatalf("load on migrated db = %d, %v; want 0", len(got), err)
	}
}

// The previous schema had llmd_turn_raw_chunks (nothing writes it any more) and
// idx_session_events_lookup, a duplicate of SessionEventRow's primary key.
// Opening such a database through AutoMigrate must drop both and keep all
// other data.
func TestAutoMigrate_DropsRawChunksAndDuplicateEventIndex(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "llmd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Close(db); err != nil {
			t.Errorf("close: %v", err)
		}
	})

	// Build the schema without data migrations, then add the old leftovers.
	if err := db.AutoMigrate(CoreModels...); err != nil {
		t.Fatalf("schema: %v", err)
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS llmd_turn_raw_chunks (
			id integer PRIMARY KEY AUTOINCREMENT, tenant_id text NOT NULL, scope_id text NOT NULL DEFAULT '',
			session_id text NOT NULL, turn_id text NOT NULL, chunk_index integer NOT NULL,
			raw_data text, completed numeric NOT NULL DEFAULT false, created_at datetime)`,
		`CREATE INDEX IF NOT EXISTS idx_turn_chunks_lookup ON llmd_turn_raw_chunks(tenant_id, scope_id, session_id, turn_id)`,
		`CREATE INDEX IF NOT EXISTS idx_session_events_lookup ON llmd_session_events(tenant_id, scope_id, session_id, seq)`,
		`INSERT INTO llmd_turn_raw_chunks (tenant_id, scope_id, session_id, turn_id, chunk_index, raw_data) VALUES ('t1','sub','s1','turn1',0,'raw')`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("old schema %q: %v", s, err)
		}
	}
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	ctx := context.Background()
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(ctx, sc, "s1"); err != nil {
		t.Fatal(err)
	}
	ev := NewSessionEventRepo(db)
	for i := 0; i < 3; i++ {
		if _, err := ev.AppendEvent(ctx, sc, "s1", `{}`); err != nil {
			t.Fatal(err)
		}
	}

	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}

	var n int64
	if err := db.Raw(`SELECT count(*) FROM sqlite_master WHERE name IN ('llmd_turn_raw_chunks','idx_turn_chunks_lookup','idx_session_events_lookup')`).Scan(&n).Error; err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d of the raw-chunk table/indexes/event lookup index still exist", n)
	}
	if c, err := ev.CountEventsForSession(ctx, sc, "s1"); err != nil || c != 3 {
		t.Fatalf("events = %d, %v; want 3 intact", c, err)
	}
	if seq, err := ev.AppendEvent(ctx, sc, "s1", `{}`); err != nil || seq != 4 {
		t.Fatalf("append after migrate = %d, %v; want 4", seq, err)
	}
	var sessions int64
	if err := db.Model(&SessionRow{}).Where("tenant_id = ? AND scope_id = ? AND session_id = ?", "t1", "sub", "s1").Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("session row count = %d, %v; want 1", sessions, err)
	}
	// Re-running is a no-op.
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
}
