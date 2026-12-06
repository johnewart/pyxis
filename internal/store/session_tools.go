package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SessionToolSetRow points a session at its current registered tool set in
// llmd_tool_sets (tenant-scoped content-addressed records).
type SessionToolSetRow struct {
	TenantID  string    `gorm:"primaryKey;size:255;not null"`
	ScopeID   string    `gorm:"primaryKey;size:255;not null"`
	SessionID string    `gorm:"primaryKey;size:255;not null"`
	SetHash   string    `gorm:"size:64;not null"`
	UpdatedAt time.Time `gorm:"not null"`
}

// TableName returns the table name.
func (SessionToolSetRow) TableName() string { return "llmd_session_tool_sets" }

// SaveSessionTools stores defs in the tool record tables and makes them the
// session's current tool set, replacing any earlier set.
func (r *SessionRepo) SaveSessionTools(ctx context.Context, sc serverutil.Scope, sessionID string, defs []*llmv1.ToolDefinition) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("session repo not configured")
	}
	sid := strings.TrimSpace(sessionID)
	if sc.TenantID == "" || sid == "" {
		return fmt.Errorf("workspace_id and session_id are required")
	}
	hash, err := NewToolRecordRepo(r.db).PutToolSet(ctx, sc, defs)
	if err != nil {
		return err
	}
	row := SessionToolSetRow{TenantID: sc.TenantID, ScopeID: sc.ScopeID, SessionID: sid, SetHash: hash, UpdatedAt: time.Now().UTC()}
	return retryBusy(func() error {
		return r.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "scope_id"}, {Name: "session_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"set_hash", "updated_at"}),
		}).Create(&row).Error
	})
}

// LoadSessionTools returns the session's current tool set, or nil when none
// was saved.
func (r *SessionRepo) LoadSessionTools(ctx context.Context, sc serverutil.Scope, sessionID string) ([]*llmv1.ToolDefinition, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("session repo not configured")
	}
	sid := strings.TrimSpace(sessionID)
	if sc.TenantID == "" || sid == "" {
		return nil, fmt.Errorf("workspace_id and session_id are required")
	}
	var row SessionToolSetRow
	err := retryBusy(func() error {
		row = SessionToolSetRow{}
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND scope_id = ? AND session_id = ?", sc.TenantID, sc.ScopeID, sid).
			First(&row).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return NewToolRecordRepo(r.db).GetToolSet(ctx, sc, row.SetHash)
}
