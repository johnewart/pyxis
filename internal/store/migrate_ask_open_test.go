package store

import (
	"context"
	"testing"
	"time"

	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
)

func indexExists(t *testing.T, db *gorm.DB, name string) bool {
	t.Helper()
	var n int64
	if err := db.Raw(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&n).Error; err != nil {
		t.Fatalf("index lookup: %v", err)
	}
	return n > 0
}

// makeOldAskOpenSchema turns a freshly migrated database back into the schema
// that predates ask_open and migration 15.
func makeOldAskOpenSchema(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, stmt := range []string{
		`DROP INDEX IF EXISTS idx_chat_messages_ask_open`,
		`ALTER TABLE llmd_chat_messages DROP COLUMN ask_open`,
		`CREATE INDEX idx_chat_session_lookup ON llmd_chat_messages (session_id, tenant_id)`,
		`CREATE INDEX idx_sessions_scope_updated ON llmd_sessions (tenant_id, scope_id, updated_at)`,
		`CREATE INDEX idx_sessions_scope_surface_updated ON llmd_sessions (tenant_id, scope_id, chat_surface, updated_at)`,
		`DELETE FROM llmd_schema_migrations WHERE version = 15`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("old schema %q: %v", stmt, err)
		}
	}
}

func TestAskOpenMigration_UpgradesOldSchema(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	makeOldAskOpenSchema(t, db)
	if db.Migrator().HasColumn(&ChatMessageRow{}, "ask_open") {
		t.Fatal("old schema still has ask_open")
	}

	const tenant, scope, sid = "t-up", "scope-up", "sess-up"
	now := time.Now().UTC()
	insert := func(msgID, kind, content string) {
		t.Helper()
		if err := db.Exec(`INSERT INTO llmd_chat_messages
(tenant_id, scope_id, session_id, turn_id, kind, role, message_id, content, created_at)
VALUES (?, ?, ?, 'turn-1', ?, 'assistant', ?, ?, ?)`, tenant, scope, sid, kind, msgID, content, now).Error; err != nil {
			t.Fatalf("insert %s: %v", msgID, err)
		}
	}
	insert("pending", ChatMsgKindAttachment, `{"id":"pending","kind":"ask_card","payload_json":"{\"status\":\"pending\"}","anchor_message_id":"u","after_tool_call_id":"call-1"}`)
	insert("answered", ChatMsgKindAttachment, `{"id":"answered","kind":"ask_card","payload_json":"{\"status\":\"pending\"}","anchor_message_id":"u","after_tool_call_id":"call-2"}`)
	insert("answered:response", ChatMsgKindAttachment, `{"id":"answered:response","kind":"ask_card_response","payload_json":"{}","anchor_message_id":"u"}`)
	insert("display", ChatMsgKindAttachment, `{"id":"display","kind":"llmd.display_card","payload_json":"{}","anchor_message_id":"u"}`)
	insert("broken", ChatMsgKindAttachment, `{"id":"broken","kind":"ask_card", not json`)

	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	repo := NewChatAttachmentRepo(db)
	check := func(label string) {
		t.Helper()
		sc := serverutil.Scope{TenantID: tenant, ScopeID: scope}
		cards, err := repo.ListOpenAskCards(context.Background(), sc)
		if err != nil {
			t.Fatalf("%s: ListOpenAskCards: %v", label, err)
		}
		if len(cards) != 1 || cards[0].CardID != "pending" {
			t.Fatalf("%s: open cards = %+v, want only pending", label, cards)
		}
		for _, name := range []string{"idx_chat_session_lookup", "idx_sessions_scope_updated", "idx_sessions_scope_surface_updated"} {
			if indexExists(t, db, name) {
				t.Fatalf("%s: index %s still present", label, name)
			}
		}
		if !indexExists(t, db, "idx_chat_messages_ask_open") {
			t.Fatalf("%s: idx_chat_messages_ask_open missing", label)
		}
		var versions int64
		if err := db.Raw(`SELECT COUNT(*) FROM llmd_schema_migrations WHERE version = 15`).Scan(&versions).Error; err != nil || versions != 1 {
			t.Fatalf("%s: migration 15 rows = %d, err %v", label, versions, err)
		}
		var open int64
		if err := db.Model(&ChatMessageRow{}).Where("ask_open = ?", true).Count(&open).Error; err != nil || open != 1 {
			t.Fatalf("%s: ask_open rows = %d, err %v", label, open, err)
		}
	}
	check("first run")
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
	check("second run")

	// The step itself is safe to run again directly.
	if err := migrateAskOpenAndDropStaleIndexes(db); err != nil {
		t.Fatalf("rerun step: %v", err)
	}
	check("step rerun")
}
