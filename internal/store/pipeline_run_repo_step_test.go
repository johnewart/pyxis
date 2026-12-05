package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

// ListAttemptsForStep returns only the asked step's attempts of the asked run
// and scope, in attempt order. The engine relies on it so fan-out children do
// not each reload the whole run's attempts.
func TestListAttemptsForStep_FiltersByStep(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "llmd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := AutoMigrate(db); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	repo := NewPipelineRunRepo(db)
	for _, id := range []string{"r1", "r2"} {
		if err := repo.CreateRun(ctx, sc, &PipelineRunRow{ID: id, DefinitionJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []PipelineStepAttemptRow{
		{ID: "a1", RunID: "r1", StepIndex: 0, Attempt: 1},
		{ID: "a2", RunID: "r1", StepIndex: 1, Attempt: 2},
		{ID: "a3", RunID: "r1", StepIndex: 1, Attempt: 1},
		{ID: "a4", RunID: "r1", StepIndex: 2, Attempt: 1},
		{ID: "a5", RunID: "r2", StepIndex: 1, Attempt: 1},
	} {
		a := a
		if err := repo.CreateAttempt(ctx, sc, &a); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.ListAttemptsForStep(ctx, sc, "r1", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "a3" || got[1].ID != "a2" {
		t.Fatalf("step 1 attempts = %+v; want a3, a2", got)
	}
	other := serverutil.Scope{TenantID: "t2", ScopeID: "sub"}
	if rows, err := repo.ListAttemptsForStep(ctx, other, "r1", 1); err != nil || len(rows) != 0 {
		t.Fatalf("other tenant = %d, %v; want 0", len(rows), err)
	}
}
