package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Image input override values and sources (LlmModelCapabilityRow).
const (
	ImageInputYes = "yes"
	ImageInputNo  = "no"

	CapabilitySourceUser    = "user"
	CapabilitySourceLearned = "learned"
)

// ModelCapability is one model's stored override.
type ModelCapability struct {
	ModelKey         string
	ImageInput       string // ImageInputYes, ImageInputNo
	ImageInputSource string // CapabilitySourceUser, CapabilitySourceLearned
}

// LlmModelCapabilityRepo persists per-model capability overrides.
type LlmModelCapabilityRepo struct {
	db *gorm.DB
}

func NewLlmModelCapabilityRepo(db *gorm.DB) *LlmModelCapabilityRepo {
	return &LlmModelCapabilityRepo{db: db}
}

func (r *LlmModelCapabilityRepo) check(sc serverutil.Scope, providerID, model string) (string, string, error) {
	if r == nil || r.db == nil {
		return "", "", fmt.Errorf("llm model capability repo not configured")
	}
	if err := requireTenant(sc); err != nil {
		return "", "", err
	}
	pid, key := strings.TrimSpace(providerID), strings.TrimSpace(model)
	if pid == "" || key == "" {
		return "", "", fmt.Errorf("provider_id and model are required")
	}
	return pid, key, nil
}

// Get returns a model's override; ok is false when there is none.
func (r *LlmModelCapabilityRepo) Get(ctx context.Context, sc serverutil.Scope, providerID, model string) (ModelCapability, bool, error) {
	pid, key, err := r.check(sc, providerID, model)
	if err != nil {
		return ModelCapability{}, false, err
	}
	var row LlmModelCapabilityRow
	err = scoped(r.db.WithContext(ctx), sc).
		Where("provider_id = ? AND model_key = ?", pid, key).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ModelCapability{}, false, nil
	}
	if err != nil {
		return ModelCapability{}, false, err
	}
	return rowToCapability(row), row.ImageInput != "", nil
}

// List returns every override for a provider, keyed by model.
func (r *LlmModelCapabilityRepo) List(ctx context.Context, sc serverutil.Scope, providerID string) (map[string]ModelCapability, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("llm model capability repo not configured")
	}
	if err := requireTenant(sc); err != nil {
		return nil, err
	}
	var rows []LlmModelCapabilityRow
	if err := scoped(r.db.WithContext(ctx), sc).
		Where("provider_id = ?", strings.TrimSpace(providerID)).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]ModelCapability, len(rows))
	for _, row := range rows {
		if row.ImageInput != "" {
			out[row.ModelKey] = rowToCapability(row)
		}
	}
	return out, nil
}

// SetImageInput stores a user override: ImageInputYes or ImageInputNo.
func (r *LlmModelCapabilityRepo) SetImageInput(ctx context.Context, sc serverutil.Scope, providerID, model, value string) error {
	if value != ImageInputYes && value != ImageInputNo {
		return fmt.Errorf("image input must be %q or %q, got %q", ImageInputYes, ImageInputNo, value)
	}
	return r.upsert(ctx, sc, providerID, model, value, CapabilitySourceUser, true)
}

// MarkLearnedNoImageInput records that a model rejected image input. It never
// replaces a user override.
func (r *LlmModelCapabilityRepo) MarkLearnedNoImageInput(ctx context.Context, sc serverutil.Scope, providerID, model string) error {
	return r.upsert(ctx, sc, providerID, model, ImageInputNo, CapabilitySourceLearned, false)
}

func (r *LlmModelCapabilityRepo) upsert(ctx context.Context, sc serverutil.Scope, providerID, model, value, source string, replaceUser bool) error {
	pid, key, err := r.check(sc, providerID, model)
	if err != nil {
		return err
	}
	row := LlmModelCapabilityRow{
		TenantID: sc.TenantID, ScopeID: sc.ScopeID, ProviderID: pid, ModelKey: key,
		ImageInput: value, ImageInputSource: source, UpdatedAt: time.Now().UTC(),
	}
	onConflict := clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "scope_id"}, {Name: "provider_id"}, {Name: "model_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"image_input", "image_input_source", "updated_at"}),
	}
	if !replaceUser {
		onConflict.Where = clause.Where{Exprs: []clause.Expression{
			clause.Neq{Column: clause.Column{Table: row.TableName(), Name: "image_input_source"}, Value: CapabilitySourceUser},
		}}
	}
	return r.db.WithContext(ctx).Clauses(onConflict).Create(&row).Error
}

// ClearImageInput removes a model's override, user-set or learned.
func (r *LlmModelCapabilityRepo) ClearImageInput(ctx context.Context, sc serverutil.Scope, providerID, model string) error {
	pid, key, err := r.check(sc, providerID, model)
	if err != nil {
		return err
	}
	return scoped(r.db.WithContext(ctx), sc).
		Where("provider_id = ? AND model_key = ?", pid, key).
		Delete(&LlmModelCapabilityRow{}).Error
}

// DeleteProvider removes every override for a provider (on unregister).
func (r *LlmModelCapabilityRepo) DeleteProvider(ctx context.Context, sc serverutil.Scope, providerID string) error {
	if r == nil || r.db == nil {
		return fmt.Errorf("llm model capability repo not configured")
	}
	if err := requireTenant(sc); err != nil {
		return err
	}
	return scoped(r.db.WithContext(ctx), sc).
		Where("provider_id = ?", strings.TrimSpace(providerID)).
		Delete(&LlmModelCapabilityRow{}).Error
}

func rowToCapability(row LlmModelCapabilityRow) ModelCapability {
	return ModelCapability{ModelKey: row.ModelKey, ImageInput: row.ImageInput, ImageInputSource: row.ImageInputSource}
}
