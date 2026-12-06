package store

import "time"

// WebhookCredentialRow is a named webhook secret owned by one tenant. The
// secret is stored in plain text, like provider API keys.
type WebhookCredentialRow struct {
	Reference string `gorm:"primaryKey;size:64"`
	TenantID  string `gorm:"not null;uniqueIndex:idx_webhook_credentials_tenant_name,priority:1"`
	Name      string `gorm:"not null;uniqueIndex:idx_webhook_credentials_tenant_name,priority:2"`
	Secret    string `gorm:"type:text"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (WebhookCredentialRow) TableName() string { return "llmd_webhook_credentials" }

// WebhookCredentialSummary is a credential without its secret.
type WebhookCredentialSummary struct {
	Reference string
	Name      string
	CreatedAt time.Time
}
