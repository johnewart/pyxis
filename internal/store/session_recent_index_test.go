package store

import (
	"strings"
	"testing"
)

// The pair session list's default order must be served by an index, not by
// sorting every session of the scope (that took 11-27s on a busy database).
// Starts from a database migrated before data migration 16, as an upgraded
// install would be.
func TestListSessionsDefaultOrderUsesRecentIndex(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)

	// The schema before migration 16: no recency indexes, migration unrecorded.
	for _, idx := range []string{sessionRecentIndex, sessionSurfaceRecentIndex} {
		if err := db.Exec("DROP INDEX IF EXISTS " + idx).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec("DELETE FROM llmd_schema_migrations WHERE version = ?", schemaMigrationSessionRecentIndex).Error; err != nil {
		t.Fatal(err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	for _, tc := range []struct{ name, where string }{
		{"all surfaces", ""},
		{"one surface", " AND s.chat_surface = 'pair'"},
	} {
		order := sessionOrderClause(ListSessionsOptions{SortBy: SessionSortLastMessageAt, Descending: true})
		q := "EXPLAIN QUERY PLAN SELECT s.session_id FROM llmd_sessions AS s WHERE s.tenant_id = 't' AND s.scope_id = 's'" +
			tc.where + " ORDER BY " + order + " LIMIT 200"
		rows, err := db.Raw(q).Rows()
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		_ = rows.Close()
		joined := strings.Join(plan, " | ")
		if !strings.Contains(joined, "_recent") || strings.Contains(joined, "TEMP B-TREE") {
			t.Errorf("%s: plan %q; want a recency index and no sort", tc.name, joined)
		}
	}
}
