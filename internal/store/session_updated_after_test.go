package store

import (
	"context"
	"testing"
	"time"

	"github.com/johnewart/pyxis/internal/serverutil"
)

func TestListSessionsUpdatedAfter(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewSessionRepo(db)
	ctx := context.Background()
	ws := "ws-updated-after"
	sc := serverutil.Scope{TenantID: ws}

	seedSession(t, db, repo, ws, "old", "Old", "build", -72*time.Hour, -70*time.Hour)
	seedSession(t, db, repo, ws, "recent", "Recent", "build", -48*time.Hour, -1*time.Hour)
	seedSession(t, db, repo, ws, "empty-new", "EmptyNew", "build", -2*time.Hour)
	seedSession(t, db, repo, ws, "empty-old", "EmptyOld", "build", -60*time.Hour)

	rows, total, err := repo.ListSessions(ctx, sc, ListSessionsOptions{
		Descending:   true,
		UpdatedAfter: listTestClock.Add(-3 * time.Hour),
	})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if total != 2 {
		t.Errorf("total = %d, want 2", total)
	}
	if got := sessionIDs(rows); !equalIDs(got, "recent", "empty-new") {
		t.Errorf("filtered = %v, want [recent empty-new]", got)
	}

	rows, total, err = repo.ListSessions(ctx, sc, ListSessionsOptions{Descending: true})
	if err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if total != 4 || len(rows) != 4 {
		t.Errorf("unfiltered total=%d rows=%d, want 4/4", total, len(rows))
	}
}
