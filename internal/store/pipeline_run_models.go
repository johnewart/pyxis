package store

import "time"

// Pipeline run statuses.
const (
	PipelineRunPending   = "pending"
	PipelineRunRunning   = "running"
	PipelineRunSucceeded = "succeeded"
	PipelineRunFailed    = "failed"
	PipelineRunCanceled  = "canceled"
)

// PipelineRunRow is one run of a pipeline, partitioned by (tenant_id, scope_id).
type PipelineRunRow struct {
	ID             string `gorm:"primaryKey;size:64"`
	TenantID       string `gorm:"not null;index:idx_pipeline_runs_scope,priority:1"`
	ScopeID        string `gorm:"not null;default:'';index:idx_pipeline_runs_scope,priority:2"`
	PipelineName   string
	DefinitionJSON string `gorm:"type:text"`
	InputJSON      string `gorm:"type:text"`
	// MetadataJSON is the caller-supplied run metadata (a JSON object of strings).
	MetadataJSON string `gorm:"type:text"`
	OutputJSON     string `gorm:"type:text"`
	Status         string `gorm:"not null;default:'pending';index:idx_pipeline_runs_scope,priority:3"`
	CurrentStep    int    `gorm:"not null;default:0"`
	FailureReason  string `gorm:"type:text"`
	SessionID      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	FinishedAt     *time.Time
}

func (PipelineRunRow) TableName() string { return "llmd_pipeline_runs" }

// PipelineStepAttemptRow is one attempt at one step of a run.
type PipelineStepAttemptRow struct {
	ID         string `gorm:"primaryKey;size:64"`
	RunID      string `gorm:"not null;uniqueIndex:idx_pipeline_attempts_key,priority:1"`
	TenantID   string `gorm:"not null;index:idx_pipeline_attempts_scope,priority:1"`
	ScopeID    string `gorm:"not null;default:'';index:idx_pipeline_attempts_scope,priority:2"`
	StepIndex  int    `gorm:"not null;uniqueIndex:idx_pipeline_attempts_key,priority:2"`
	Attempt    int    `gorm:"not null;uniqueIndex:idx_pipeline_attempts_key,priority:3"`
	StepName   string
	Status     string `gorm:"not null;default:'running'"`
	InputJSON  string `gorm:"type:text"`
	OutputJSON string `gorm:"type:text"`
	Reasons    string `gorm:"type:text"`
	SessionID  string
	TurnID     string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	FinishedAt *time.Time
}

func (PipelineStepAttemptRow) TableName() string { return "llmd_pipeline_step_attempts" }
