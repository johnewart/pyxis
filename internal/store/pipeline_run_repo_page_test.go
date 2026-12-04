package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/johnewart/pyxis/internal/serverutil"
)

// ListRunsPage filters by status and pages in SQL, newest first, scoped to the tenant.
func TestListRunsPage_FiltersAndPagesInSQL(t *testing.T) {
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
	repo := NewPipelineRunRepo(db)
	sc := serverutil.Scope{TenantID: "t1", ScopeID: "sub"}
	other := serverutil.Scope{TenantID: "t2", ScopeID: "sub"}
	for i := 1; i <= 5; i++ {
		st := PipelineRunSucceeded
		if i%2 == 0 {
			st = PipelineRunFailed
		}
		if err := repo.CreateRun(ctx, sc, &PipelineRunRow{ID: fmt.Sprintf("r%d", i), Status: st, DefinitionJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.CreateRun(ctx, other, &PipelineRunRow{ID: "x1", Status: PipelineRunSucceeded, DefinitionJSON: "{}"}); err != nil {
		t.Fatal(err)
	}

	ids := func(rows []PipelineRunRow) string {
		s := ""
		for _, r := range rows {
			s += r.ID + ","
		}
		return s
	}
	page, err := repo.ListRunsPage(ctx, sc, []string{PipelineRunSucceeded}, 2, "")
	if err != nil || ids(page) != "r5,r3," {
		t.Fatalf("page 1 = %q, %v; want r5,r3,", ids(page), err)
	}
	// A run created between page requests must not shift the next page.
	if err := repo.CreateRun(ctx, sc, &PipelineRunRow{ID: "r6", Status: PipelineRunSucceeded, DefinitionJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	page, err = repo.ListRunsPage(ctx, sc, []string{PipelineRunSucceeded}, 2, "r3")
	if err != nil || ids(page) != "r1," {
		t.Fatalf("page 2 = %q, %v; want r1,", ids(page), err)
	}
	all, err := repo.ListRunsPage(ctx, sc, nil, 0, "")
	if err != nil || len(all) != 6 {
		t.Fatalf("all = %d, %v; want 6", len(all), err)
	}
	if _, err := repo.ListRunsPage(ctx, sc, nil, 2, "x1"); !errors.Is(err, ErrPipelineRunNotFound) {
		t.Fatalf("foreign cursor err = %v; want not found", err)
	}
	failed, err := repo.ListRunsPage(ctx, sc, []string{PipelineRunFailed}, 10, "")
	if err != nil || ids(failed) != "r4,r2," {
		t.Fatalf("failed = %q, %v; want r4,r2,", ids(failed), err)
	}
}
