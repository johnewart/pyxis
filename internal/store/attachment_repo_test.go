package store

import (
	"context"
	"encoding/json"
	"github.com/johnewart/pyxis/internal/serverutil"
	"testing"

	"gorm.io/gorm"
)

// seedAnchorMessage inserts a minimal chat message row so ChatAttachmentRepo.Upsert
// can resolve an anchor turn for it.
func seedAnchorMessage(t *testing.T, db *gorm.DB, ws, sid, turnID, messageID, role string) {
	t.Helper()
	if err := db.Create(&ChatMessageRow{
		TenantID: ws, SessionID: sid, TurnID: turnID,
		Kind: ChatMsgKindUser, Role: role, MessageID: messageID, Content: "hi",
	}).Error; err != nil {
		t.Fatalf("seed anchor message: %v", err)
	}
}

func TestChatAttachmentRepo_UpsertAndLoad(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewChatAttachmentRepo(db)
	ctx := context.Background()

	const ws, sid = "ws-att", "sess-att"
	seedAnchorMessage(t, db, ws, sid, "turn-1", "user-1", "user")

	if err := repo.Upsert(ctx, serverutil.Scope{TenantID: ws}, sid, "user-1", AttachmentInput{
		ID: "card-1", Kind: "ask_card", PayloadJSON: `{"title":"Pick one"}`,
	}); err != nil {
		t.Fatalf("Upsert (display-only): %v", err)
	}
	if err := repo.Upsert(ctx, serverutil.Scope{TenantID: ws}, sid, "user-1", AttachmentInput{
		ID: "card-1-response", Kind: "ask_card_response", PayloadJSON: `{"selected":["A"]}`,
		Content: "Selected: A.",
	}); err != nil {
		t.Fatalf("Upsert (with content): %v", err)
	}

	rows, err := repo.LoadRows(ctx, serverutil.Scope{TenantID: ws}, sid)
	if err != nil {
		t.Fatalf("LoadRows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("want 2 rows, got %d", len(rows))
	}
}

// A card from a tool called over MCP (a CLI provider) is anchored to a call id
// that is never a transcript row; the row records the turn it was made in so
// a client can still place it, and a later write of the same card keeps it.
func TestChatAttachmentRepo_RecordsTurnMessageID(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewChatAttachmentRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "ws-turn"}
	const sid = "sess-turn"

	turnOf := func(id string) string {
		t.Helper()
		rows, err := repo.LoadRows(ctx, sc, sid)
		if err != nil {
			t.Fatalf("LoadRows: %v", err)
		}
		for _, r := range rows {
			var c attachmentRowContent
			if err := json.Unmarshal([]byte(r.Content), &c); err != nil {
				t.Fatalf("decode row: %v", err)
			}
			if c.ID == id {
				return c.TurnMessageID
			}
		}
		t.Fatalf("attachment %q not stored", id)
		return ""
	}
	card := AttachmentInput{ID: "chart-1", Kind: "llmd.display_card", PayloadJSON: `{"type":"chart"}`, AfterToolCallID: "mcp-1"}

	// No user message yet: nothing to record, and the write still succeeds.
	if err := repo.Upsert(ctx, sc, sid, "mcp-0", AttachmentInput{ID: "early", Kind: "k", PayloadJSON: `{}`}); err != nil {
		t.Fatalf("Upsert with no user message: %v", err)
	}
	if got := turnOf("early"); got != "" {
		t.Fatalf("turn with no user message = %q, want empty", got)
	}

	seedAnchorMessage(t, db, sc.TenantID, sid, "turn-1", "user-1", "user")
	seedAnchorMessage(t, db, sc.TenantID, sid, "turn-2", "user-2", "user")
	if err := repo.Upsert(ctx, sc, sid, "mcp-1", card); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if got := turnOf("chart-1"); got != "user-2" {
		t.Fatalf("turn = %q, want the latest user message user-2", got)
	}

	seedAnchorMessage(t, db, sc.TenantID, sid, "turn-3", "user-3", "user")
	if err := repo.Upsert(ctx, sc, sid, "mcp-1", card); err != nil {
		t.Fatalf("re-Upsert: %v", err)
	}
	if got := turnOf("chart-1"); got != "user-2" {
		t.Fatalf("turn after rewrite = %q, want it kept as user-2", got)
	}
}

func TestChatAttachmentRepo_LoadRowsContaining(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewChatAttachmentRepo(db)
	ctx := context.Background()
	sc := serverutil.Scope{TenantID: "ws-like"}
	other := serverutil.Scope{TenantID: "ws-other"}
	const sid = "sess-like"
	for _, s := range []serverutil.Scope{sc, other} {
		seedAnchorMessage(t, db, s.TenantID, sid, "turn-1", "user-1", "user")
		seedAnchorMessage(t, db, s.TenantID, "sess-2", "turn-1", "user-1", "user")
	}
	put := func(s serverutil.Scope, session, id, payload string) {
		t.Helper()
		if err := repo.Upsert(ctx, s, session, "user-1", AttachmentInput{ID: id, Kind: "k", PayloadJSON: payload}); err != nil {
			t.Fatalf("Upsert %s: %v", id, err)
		}
	}
	put(sc, sid, "hit", `{"savedAnswer":1}`)
	put(sc, sid, "miss", `{"other":1}`)
	put(sc, sid, "pct", `{"v":"100%_done\\x"}`)
	put(sc, sid, "pct-miss", `{"v":"100Xdone"}`)
	put(sc, "sess-2", "other-session", `{"savedAnswer":2}`)
	put(other, sid, "other-tenant", `{"savedAnswer":3}`)

	ids := func(needle string) []string {
		t.Helper()
		rows, err := repo.LoadRowsContaining(ctx, sc, sid, needle)
		if err != nil {
			t.Fatalf("LoadRowsContaining: %v", err)
		}
		var out []string
		for _, r := range rows {
			var c attachmentRowContent
			if err := json.Unmarshal([]byte(r.Content), &c); err != nil {
				t.Fatalf("decode: %v", err)
			}
			out = append(out, c.ID)
		}
		return out
	}
	if got := ids("savedAnswer"); len(got) != 1 || got[0] != "hit" {
		t.Fatalf("savedAnswer rows = %v, want [hit]", got)
	}
	// % and _ are literal, not wildcards.
	if got := ids("100%_done"); len(got) != 1 || got[0] != "pct" {
		t.Fatalf("wildcard needle rows = %v, want [pct]", got)
	}
	// A backslash is literal too (stored JSON-escaped as two backslashes).
	if got := ids(`\\x`); len(got) != 1 || got[0] != "pct" {
		t.Fatalf("backslash needle rows = %v, want [pct]", got)
	}
	if got := ids(""); len(got) != 0 {
		t.Fatalf("empty needle rows = %v, want none", got)
	}
}

func TestChatAttachmentRepo_ListInjectableContent(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewChatAttachmentRepo(db)
	ctx := context.Background()

	const ws, sid = "ws-inj", "sess-inj"
	seedAnchorMessage(t, db, ws, sid, "turn-1", "user-1", "user")

	// Display-only attachment: no Content, must be excluded from injections.
	if err := repo.Upsert(ctx, serverutil.Scope{TenantID: ws}, sid, "user-1", AttachmentInput{
		ID: "card-1", Kind: "ask_card", PayloadJSON: `{"title":"Pick one"}`,
	}); err != nil {
		t.Fatalf("Upsert display-only: %v", err)
	}
	// Provider-facing attachment: has Content, must be included.
	if err := repo.Upsert(ctx, serverutil.Scope{TenantID: ws}, sid, "user-1", AttachmentInput{
		ID: "card-1-response", Kind: "ask_card_response",
		PayloadJSON: `{"selected":["A"]}`,
		Content:     "Selected: A.",
	}); err != nil {
		t.Fatalf("Upsert with content: %v", err)
	}

	injections, err := repo.ListInjectableContent(ctx, serverutil.Scope{TenantID: ws}, sid)
	if err != nil {
		t.Fatalf("ListInjectableContent: %v", err)
	}
	if len(injections) != 1 {
		t.Fatalf("want 1 injectable row, got %d: %+v", len(injections), injections)
	}
	if injections[0].AnchorMessageID != "user-1" || injections[0].Content != "Selected: A." {
		t.Fatalf("injection mismatch: %+v", injections[0])
	}
}

func openCardIDs(t *testing.T, repo *ChatAttachmentRepo, sc serverutil.Scope) []string {
	t.Helper()
	cards, err := repo.ListOpenAskCards(context.Background(), sc)
	if err != nil {
		t.Fatalf("ListOpenAskCards: %v", err)
	}
	ids := []string{}
	for _, c := range cards {
		ids = append(ids, c.CardID)
	}
	return ids
}

func sameIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestListOpenAskCards_OpenThenAnswered(t *testing.T) {
	t.Parallel()
	db := NewTestSQLite(t)
	repo := NewChatAttachmentRepo(db)
	ctx := context.Background()
	const tenant, scope, sid = "t-open", "scope-b", "sess-open"
	sc := serverutil.Scope{TenantID: tenant, ScopeID: scope}
	if err := db.Create(&ChatMessageRow{
		TenantID: tenant, ScopeID: scope, SessionID: sid, TurnID: "turn-1",
		Kind: ChatMsgKindUser, Role: "user", MessageID: "user-1", Content: "hi",
	}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	pending := `{"status":"pending"}`
	up := func(id, kind, payload, call string) {
		t.Helper()
		if err := repo.Upsert(ctx, sc, sid, "user-1", AttachmentInput{ID: id, Kind: kind, PayloadJSON: payload, AfterToolCallID: call}); err != nil {
			t.Fatalf("Upsert %s: %v", id, err)
		}
	}
	up("c1", AskCardKind, pending, "call-1")
	up("c2", AskCardKind, pending, "call-2")
	up("noCall", AskCardKind, pending, "")
	up("done", AskCardKind, `{"status":"answered"}`, "call-3")
	up("other", "llmd.display_card", `{}`, "call-4")

	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c1", "c2"}) {
		t.Fatalf("open cards = %v, want [c1 c2]", got)
	}
	// Tenant-wide covers the scope; a different scope sees nothing.
	if got := openCardIDs(t, repo, serverutil.Scope{TenantID: tenant}); !sameIDs(got, []string{"c1", "c2"}) {
		t.Fatalf("tenant-wide open cards = %v", got)
	}
	if got := openCardIDs(t, repo, serverutil.Scope{TenantID: tenant, ScopeID: "other-scope"}); len(got) != 0 {
		t.Fatalf("other scope open cards = %v", got)
	}

	up(AskCardResponseID("c1"), AskCardResponseKind, `{}`, "")
	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c2"}) {
		t.Fatalf("after answer = %v, want [c2]", got)
	}
	// Corrupt content of rows that are not open: they must never be read.
	if err := db.Exec(`UPDATE llmd_chat_messages SET content = 'not json' WHERE message_id IN ('c1', 'done', 'other')`).Error; err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c2"}) {
		t.Fatalf("with corrupted closed rows = %v, want [c2]", got)
	}
	// Removing the answer re-opens the card; re-writing the card keeps it answered-aware.
	if err := repo.Delete(ctx, sc, sid, AskCardResponseID("c1")); err != nil {
		t.Fatalf("Delete response: %v", err)
	}
	// c1's content is corrupt now, so recompute treats it as not open.
	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c2"}) {
		t.Fatalf("after response delete (corrupt card) = %v", got)
	}
	up("c1", AskCardKind, pending, "call-1")
	up(AskCardResponseID("c1"), AskCardResponseKind, `{}`, "")
	up("c1", AskCardKind, pending, "call-1") // rewrite while answered stays closed
	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c2"}) {
		t.Fatalf("rewritten answered card = %v", got)
	}
	if err := repo.Delete(ctx, sc, sid, AskCardResponseID("c1")); err != nil {
		t.Fatalf("Delete response: %v", err)
	}
	if got := openCardIDs(t, repo, sc); !sameIDs(got, []string{"c1", "c2"}) && !sameIDs(got, []string{"c2", "c1"}) {
		t.Fatalf("after response delete = %v, want c1 and c2", got)
	}
}
