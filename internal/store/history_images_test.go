package store

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Images on user and tool messages must come back with the same MIME type and bytes.
func TestHistory_imagesRoundTrip(t *testing.T) {
	const sid = "sess-img"
	h := NewHistory(NewTestSQLite(t), serverutil.Scope{TenantID: "ws-img"}, sid)
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3}
	jpg := []byte{0xff, 0xd8, 0xff, 0xe0, 9}
	h.Store(sid, &llmv1.Message{Id: "u1", Role: "user", Content: "look", Images: []*llmv1.ImagePart{
		{MimeType: "image/png", Data: png}, {MimeType: "image/jpeg", Data: jpg},
	}})
	h.Store(sid, &llmv1.Message{Id: "t1", Role: "tool", ToolCallId: "c1", Content: "ok", Images: []*llmv1.ImagePart{
		{MimeType: "image/png", Data: png},
	}})
	h.Store(sid, &llmv1.Message{Id: "u2", Role: "user", Content: "plain"})

	got := h.History(sid, 0)
	if len(got) != 3 {
		t.Fatalf("messages = %d, want 3", len(got))
	}
	u := got[0].GetImages()
	if len(u) != 2 || u[0].GetMimeType() != "image/png" || !bytes.Equal(u[0].GetData(), png) ||
		u[1].GetMimeType() != "image/jpeg" || !bytes.Equal(u[1].GetData(), jpg) {
		t.Fatalf("user images = %v", u)
	}
	tl := got[1].GetImages()
	if len(tl) != 1 || !bytes.Equal(tl[0].GetData(), png) {
		t.Fatalf("tool images = %v", tl)
	}
	if len(got[2].GetImages()) != 0 {
		t.Fatalf("plain message has images: %v", got[2].GetImages())
	}
}

// A database created before images_json existed must still load its rows after
// AutoMigrate, and accept new image rows.
func TestAutoMigrate_AddsImagesJSONColumn(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "llmd.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := Close(db); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	if err := db.AutoMigrate(CoreModels...); err != nil {
		t.Fatalf("schema: %v", err)
	}
	if err := db.Migrator().DropColumn(&ChatMessageRow{}, "images_json"); err != nil {
		t.Fatalf("drop images_json: %v", err)
	}
	if db.Migrator().HasColumn(&ChatMessageRow{}, "images_json") {
		t.Fatal("images_json still present")
	}
	if err := db.Exec(`INSERT INTO llmd_chat_messages (tenant_id, scope_id, session_id, turn_id, kind, role, message_id, content, created_at)
		VALUES ('ws-old','','s1','turn1','user','user','old1','old text', CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatalf("insert old row: %v", err)
	}
	if err := AutoMigrate(db); err != nil {
		t.Fatalf("AutoMigrate old schema: %v", err)
	}
	if !db.Migrator().HasColumn(&ChatMessageRow{}, "images_json") {
		t.Fatal("images_json missing after migrate")
	}
	h := NewHistory(db, serverutil.Scope{TenantID: "ws-old"}, "s1")
	h.Store("s1", &llmv1.Message{Id: "new1", Role: "user", Content: "new", Images: []*llmv1.ImagePart{{MimeType: "image/png", Data: []byte{1, 2, 3}}}})
	got := h.History("s1", 0)
	if len(got) != 2 || got[0].GetContent() != "old text" || len(got[0].GetImages()) != 0 {
		t.Fatalf("old row after migrate = %v", got)
	}
	if im := got[1].GetImages(); len(im) != 1 || !bytes.Equal(im[0].GetData(), []byte{1, 2, 3}) {
		t.Fatalf("new row images = %v", im)
	}
}

type imgSQLCapture struct {
	logger.Interface
	mu   sync.Mutex
	sqls []string
}

func (c *imgSQLCapture) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	sql, _ := fc()
	c.mu.Lock()
	c.sqls = append(c.sqls, sql)
	c.mu.Unlock()
}

// Session lists and token counts must never select image bytes.
func TestListQueriesOmitImagesColumn(t *testing.T) {
	db := NewTestSQLite(t)
	sc := serverutil.Scope{TenantID: "ws-lq"}
	h := NewHistory(db, sc, "s1")
	if err := NewSessionRepo(db).CreateSessionRowIfMissing(context.Background(), sc, "s1"); err != nil {
		t.Fatal(err)
	}
	h.Store("s1", &llmv1.Message{Id: "u1", Role: "user", Content: "x", Images: []*llmv1.ImagePart{{MimeType: "image/png", Data: []byte{1}}}})

	cap := &imgSQLCapture{Interface: logger.Discard}
	cdb := db.Session(&gorm.Session{Logger: cap})
	if _, _, err := NewSessionRepo(cdb).ListSessions(context.Background(), sc, ListSessionsOptions{}); err != nil {
		t.Fatal(err)
	}
	NewHistory(cdb, sc, "s1").TokenCount("s1")
	if len(cap.sqls) == 0 {
		t.Fatal("no queries captured")
	}
	for _, s := range cap.sqls {
		if strings.Contains(s, "images_json") {
			t.Errorf("list query selects images_json: %s", s)
		}
	}
}
