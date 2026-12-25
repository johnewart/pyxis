package store

import "testing"

func TestRenameScopeMovesScopeAndChildren(t *testing.T) {
	db := NewTestSQLite(t)
	ins := func(scope, sid string) {
		t.Helper()
		if err := db.Exec(`INSERT INTO llmd_chat_messages (tenant_id, scope_id, session_id, turn_id, kind, role, message_id, content, created_at)
			VALUES ('t', ?, ?, 'u', 'text', 'user', ?, 'hi', CURRENT_TIMESTAMP)`, scope, sid, sid+"-m").Error; err != nil {
			t.Fatal(err)
		}
	}
	ins("old", "s1")
	ins("old--set-a", "s2")
	ins("older", "s3") // shares a prefix, is not a child
	n, err := RenameScope(db, "old", "new", "--")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("moved %d rows, want 2", n)
	}
	var scopes []string
	if err := db.Raw(`SELECT scope_id FROM llmd_chat_messages ORDER BY session_id`).Scan(&scopes).Error; err != nil {
		t.Fatal(err)
	}
	if want := []string{"new", "new--set-a", "older"}; len(scopes) != 3 || scopes[0] != want[0] || scopes[1] != want[1] || scopes[2] != want[2] {
		t.Fatalf("scopes %v, want %v", scopes, want)
	}
	if _, err := RenameScope(db, "older", "new", ""); err == nil {
		t.Fatal("renaming onto a scope with rows must be refused")
	}
}
