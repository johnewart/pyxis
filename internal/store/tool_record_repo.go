package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"

	llmv1 "github.com/johnewart/pyxis/gen/llmv1"
	"github.com/johnewart/pyxis/internal/serverutil"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrToolSetNotFound is returned when a tool set does not exist for the tenant.
var ErrToolSetNotFound = errors.New("tool set not found")

// ErrToolRecordNotFound is returned when a call record does not exist for the tenant.
var ErrToolRecordNotFound = errors.New("tool call record not found")

// ToolDefinitionRow is one distinct tool definition, keyed by (tenant, hash).
// Bytes is the deterministic protobuf encoding of llmv1.ToolDefinition.
type ToolDefinitionRow struct {
	TenantID string `gorm:"primaryKey;size:255;not null"`
	Hash     string `gorm:"primaryKey;size:64;not null"`
	Bytes    []byte `gorm:"not null"`
}

// TableName returns the table name.
func (ToolDefinitionRow) TableName() string { return "llmd_tool_definitions" }

// ToolSetRow is one distinct set of definitions: the sorted definition hashes,
// newline-separated (pointers only).
type ToolSetRow struct {
	TenantID    string `gorm:"primaryKey;size:255;not null"`
	Hash        string `gorm:"primaryKey;size:64;not null"`
	Definitions string `gorm:"column:definition_hashes;not null"`
}

// TableName returns the table name.
func (ToolSetRow) TableName() string { return "llmd_tool_sets" }

// ToolCallRecordRow holds only the two set hashes for one turn.
type ToolCallRecordRow struct {
	TenantID          string `gorm:"primaryKey;size:255;not null"`
	SessionID         string `gorm:"primaryKey;size:255;not null"`
	TurnSeq           int64  `gorm:"primaryKey;autoIncrement:false;not null"`
	RegisteredSetHash string `gorm:"size:64;not null"`
	OfferedSetHash    string `gorm:"size:64;not null"`
}

// TableName returns the table name.
func (ToolCallRecordRow) TableName() string { return "llmd_tool_call_records" }

// ToolRecordRepo is the only data-access surface for tool records.
type ToolRecordRepo struct {
	db *gorm.DB
}

// NewToolRecordRepo returns a repo backed by db, or nil if db is nil.
func NewToolRecordRepo(db *gorm.DB) *ToolRecordRepo {
	if db == nil {
		return nil
	}
	return &ToolRecordRepo{db: db}
}

func (r *ToolRecordRepo) ok() error {
	if r == nil || r.db == nil {
		return errors.New("tool record repo not configured")
	}
	return nil
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// PutToolSet stores each definition and then the set, idempotently, and
// returns the set hash. The same tools in any order give the same hash.
func (r *ToolRecordRepo) PutToolSet(ctx context.Context, sc serverutil.Scope, defs []*llmv1.ToolDefinition) (string, error) {
	if err := r.ok(); err != nil {
		return "", err
	}
	byHash := map[string][]byte{}
	for _, d := range defs {
		if d == nil {
			return "", errors.New("put tool set: nil definition")
		}
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(d)
		if err != nil {
			return "", fmt.Errorf("put tool set: marshal definition: %w", err)
		}
		byHash[hashHex(b)] = b
	}
	hashes := make([]string, 0, len(byHash))
	for h := range byHash {
		hashes = append(hashes, h)
	}
	sort.Strings(hashes)
	setHash := hashHex([]byte(strings.Join(hashes, "\n")))
	err := retryBusy(func() error {
		return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, h := range hashes {
				row := ToolDefinitionRow{TenantID: sc.TenantID, Hash: h, Bytes: byHash[h]}
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "hash"}},
					DoNothing: true,
				}).Create(&row).Error; err != nil {
					return err
				}
			}
			set := ToolSetRow{TenantID: sc.TenantID, Hash: setHash, Definitions: strings.Join(hashes, "\n")}
			return tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "hash"}},
				DoNothing: true,
			}).Create(&set).Error
		})
	})
	if err != nil {
		return "", err
	}
	return setHash, nil
}

// GetToolSet returns the set's definitions sorted by hash, or ErrToolSetNotFound.
func (r *ToolRecordRepo) GetToolSet(ctx context.Context, sc serverutil.Scope, hash string) ([]*llmv1.ToolDefinition, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var set ToolSetRow
	err := retryBusy(func() error {
		set = ToolSetRow{}
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND hash = ?", sc.TenantID, hash).First(&set).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrToolSetNotFound
	}
	if err != nil {
		return nil, err
	}
	out := make([]*llmv1.ToolDefinition, 0)
	if set.Definitions == "" {
		return out, nil
	}
	for _, h := range strings.Split(set.Definitions, "\n") {
		var row ToolDefinitionRow
		err := retryBusy(func() error {
			row = ToolDefinitionRow{}
			return r.db.WithContext(ctx).
				Where("tenant_id = ? AND hash = ?", sc.TenantID, h).First(&row).Error
		})
		if err != nil {
			return nil, fmt.Errorf("get tool set: definition %s: %w", h, err)
		}
		d := new(llmv1.ToolDefinition)
		if err := proto.Unmarshal(row.Bytes, d); err != nil {
			return nil, fmt.Errorf("get tool set: unmarshal definition %s: %w", h, err)
		}
		out = append(out, d)
	}
	return out, nil
}

// PutCallRecord upserts the call record for a session's turn.
func (r *ToolRecordRepo) PutCallRecord(ctx context.Context, sc serverutil.Scope, sessionID string, turnSeq int64, registeredHash, offeredHash string) error {
	if err := r.ok(); err != nil {
		return err
	}
	row := ToolCallRecordRow{TenantID: sc.TenantID, SessionID: sessionID, TurnSeq: turnSeq,
		RegisteredSetHash: registeredHash, OfferedSetHash: offeredHash}
	return retryBusy(func() error {
		return r.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "session_id"}, {Name: "turn_seq"}},
			DoUpdates: clause.AssignmentColumns([]string{"registered_set_hash", "offered_set_hash"}),
		}).Create(&row).Error
	})
}

// GetCallRecord returns the registered and offered set hashes, or ErrToolRecordNotFound.
func (r *ToolRecordRepo) GetCallRecord(ctx context.Context, sc serverutil.Scope, sessionID string, turnSeq int64) (registeredHash, offeredHash string, err error) {
	if err := r.ok(); err != nil {
		return "", "", err
	}
	var row ToolCallRecordRow
	err = retryBusy(func() error {
		row = ToolCallRecordRow{}
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND session_id = ? AND turn_seq = ?", sc.TenantID, sessionID, turnSeq).
			First(&row).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", "", ErrToolRecordNotFound
	}
	if err != nil {
		return "", "", err
	}
	return row.RegisteredSetHash, row.OfferedSetHash, nil
}
