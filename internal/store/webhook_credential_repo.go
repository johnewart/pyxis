package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
)

// ErrWebhookCredentialNotFound is returned when no credential matches the tenant and key.
var ErrWebhookCredentialNotFound = errors.New("webhook credential not found")

// ErrWebhookCredentialExists is returned when the tenant already has that name.
var ErrWebhookCredentialExists = errors.New("webhook credential name already exists")

// WebhookCredentialRepo stores tenant-scoped webhook credentials.
type WebhookCredentialRepo struct{ db *gorm.DB }

func NewWebhookCredentialRepo(db *gorm.DB) *WebhookCredentialRepo {
	return &WebhookCredentialRepo{db: db}
}

func newWebhookCredentialRef() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate credential reference: %w", err)
	}
	return "cred_" + hex.EncodeToString(b), nil
}

// Create saves a credential and returns its new reference.
func (r *WebhookCredentialRepo) Create(ctx context.Context, tenantID, name, secret string) (string, error) {
	if err := requireTenant(serverutil.Scope{TenantID: tenantID}); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("webhook credential name is required")
	}
	var n int64
	if err := r.db.WithContext(ctx).Model(&WebhookCredentialRow{}).
		Where("tenant_id = ? AND name = ?", tenantID, name).Count(&n).Error; err != nil {
		return "", fmt.Errorf("check webhook credential name: %w", err)
	}
	if n > 0 {
		return "", ErrWebhookCredentialExists
	}
	ref, err := newWebhookCredentialRef()
	if err != nil {
		return "", err
	}
	row := &WebhookCredentialRow{Reference: ref, TenantID: tenantID, Name: name, Secret: secret}
	if err := r.db.WithContext(ctx).Create(row).Error; err != nil {
		return "", fmt.Errorf("create webhook credential: %w", err)
	}
	return ref, nil
}

func (r *WebhookCredentialRepo) getWhere(ctx context.Context, tenantID, col, val string) (*WebhookCredentialRow, error) {
	if err := requireTenant(serverutil.Scope{TenantID: tenantID}); err != nil {
		return nil, err
	}
	var row WebhookCredentialRow
	err := r.db.WithContext(ctx).Where("tenant_id = ? AND "+col+" = ?", tenantID, val).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrWebhookCredentialNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get webhook credential: %w", err)
	}
	return &row, nil
}

// Get returns the credential with the given reference.
func (r *WebhookCredentialRepo) Get(ctx context.Context, tenantID, ref string) (*WebhookCredentialRow, error) {
	return r.getWhere(ctx, tenantID, "reference", ref)
}

// Resolve returns the secret for a reference owned by the tenant. It
// satisfies toolseam.CredentialResolver.
func (r *WebhookCredentialRepo) Resolve(ctx context.Context, tenantID, ref string) (string, error) {
	row, err := r.Get(ctx, tenantID, ref)
	if err != nil {
		return "", err
	}
	return row.Secret, nil
}

// GetByName returns the credential with the given name.
func (r *WebhookCredentialRepo) GetByName(ctx context.Context, tenantID, name string) (*WebhookCredentialRow, error) {
	return r.getWhere(ctx, tenantID, "name", name)
}

// List returns the tenant's credentials without secrets.
func (r *WebhookCredentialRepo) List(ctx context.Context, tenantID string) ([]WebhookCredentialSummary, error) {
	if err := requireTenant(serverutil.Scope{TenantID: tenantID}); err != nil {
		return nil, err
	}
	var out []WebhookCredentialSummary
	err := r.db.WithContext(ctx).Model(&WebhookCredentialRow{}).
		Select("reference", "name", "created_at").
		Where("tenant_id = ?", tenantID).Order("name").Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("list webhook credentials: %w", err)
	}
	return out, nil
}

// Delete removes a credential, or returns ErrWebhookCredentialNotFound.
func (r *WebhookCredentialRepo) Delete(ctx context.Context, tenantID, ref string) error {
	if err := requireTenant(serverutil.Scope{TenantID: tenantID}); err != nil {
		return err
	}
	res := r.db.WithContext(ctx).Where("tenant_id = ? AND reference = ?", tenantID, ref).Delete(&WebhookCredentialRow{})
	if res.Error != nil {
		return fmt.Errorf("delete webhook credential: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrWebhookCredentialNotFound
	}
	return nil
}
