package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/johnewart/pyxis/internal/serverutil"
	"gorm.io/gorm"
)

// ErrPipelineRunNotFound is returned when a run or attempt does not exist in the scope.
var ErrPipelineRunNotFound = errors.New("pipeline run not found")

// PipelineRunRepo is the only data-access surface for pipeline runs and attempts.
type PipelineRunRepo struct {
	db *gorm.DB
}

// NewPipelineRunRepo returns a repo backed by db, or nil if db is nil.
func NewPipelineRunRepo(db *gorm.DB) *PipelineRunRepo {
	if db == nil {
		return nil
	}
	return &PipelineRunRepo{db: db}
}

func (r *PipelineRunRepo) ok() error {
	if r == nil || r.db == nil {
		return errors.New("pipeline run repo not configured")
	}
	return nil
}

// CreateRun inserts a run; its tenant and scope are set from sc.
func (r *PipelineRunRepo) CreateRun(ctx context.Context, sc serverutil.Scope, row *PipelineRunRow) error {
	if err := r.ok(); err != nil {
		return err
	}
	if row == nil || strings.TrimSpace(row.ID) == "" {
		return errors.New("create pipeline run: id is required")
	}
	row.TenantID, row.ScopeID = sc.TenantID, sc.ScopeID
	if row.Status == "" {
		row.Status = PipelineRunPending
	}
	return retryBusy(func() error { return r.db.WithContext(ctx).Create(row).Error })
}

// UpdateRun saves every mutable field of a run that exists in the scope.
func (r *PipelineRunRepo) UpdateRun(ctx context.Context, sc serverutil.Scope, row *PipelineRunRow) error {
	if err := r.ok(); err != nil {
		return err
	}
	if row == nil {
		return errors.New("update pipeline run: nil row")
	}
	var affected int64
	err := retryBusy(func() error {
		res := r.db.WithContext(ctx).Model(&PipelineRunRow{}).
			Where("tenant_id = ? AND scope_id = ? AND id = ?", sc.TenantID, sc.ScopeID, row.ID).
			Select("*").Omit("id", "tenant_id", "scope_id", "created_at").Updates(row)
		affected = res.RowsAffected
		return res.Error
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrPipelineRunNotFound
	}
	return nil
}

// GetRun returns one run in the scope, or ErrPipelineRunNotFound.
func (r *PipelineRunRepo) GetRun(ctx context.Context, sc serverutil.Scope, id string) (*PipelineRunRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var row PipelineRunRow
	err := retryBusy(func() error {
		row = PipelineRunRow{}
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND scope_id = ? AND id = ?", sc.TenantID, sc.ScopeID, strings.TrimSpace(id)).
			First(&row).Error
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPipelineRunNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ListRuns lists the scope's runs, newest first.
func (r *PipelineRunRepo) ListRuns(ctx context.Context, sc serverutil.Scope) ([]PipelineRunRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var rows []PipelineRunRow
	err := retryBusy(func() error {
		rows = nil
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND scope_id = ?", sc.TenantID, sc.ScopeID).
			Order("created_at DESC").Find(&rows).Error
	})
	return rows, err
}

// ListRunsPage lists the scope's runs, newest first (created_at DESC, id DESC),
// filtered by statuses (empty means all), at most limit rows (limit <= 0 means
// no limit). afterID is a keyset cursor: when set, only runs that sort after
// that run are returned, so runs inserted between pages are neither repeated
// nor skipped. An afterID that is not a run in the scope is
// ErrPipelineRunNotFound.
func (r *PipelineRunRepo) ListRunsPage(ctx context.Context, sc serverutil.Scope, statuses []string, limit int, afterID string) ([]PipelineRunRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	afterID = strings.TrimSpace(afterID)
	if afterID != "" {
		if _, err := r.GetRun(ctx, sc, afterID); err != nil {
			return nil, err
		}
	}
	var rows []PipelineRunRow
	err := retryBusy(func() error {
		rows = nil
		q := r.db.WithContext(ctx).Where("tenant_id = ? AND scope_id = ?", sc.TenantID, sc.ScopeID)
		if len(statuses) > 0 {
			q = q.Where("status IN ?", statuses)
		}
		if afterID != "" {
			// Compare against the stored cursor row so the values match exactly.
			cur := r.db.Model(&PipelineRunRow{}).Select("created_at").
				Where("tenant_id = ? AND scope_id = ? AND id = ?", sc.TenantID, sc.ScopeID, afterID)
			q = q.Where("created_at < (?) OR (created_at = (?) AND id < ?)", cur, cur, afterID)
		}
		q = q.Order("created_at DESC, id DESC")
		if limit > 0 {
			q = q.Limit(limit)
		}
		return q.Find(&rows).Error
	})
	return rows, err
}

// ListUnfinishedRuns lists pending and running runs across every scope, oldest
// first, so an engine can resume them after a restart. Each row carries its
// own tenant and scope.
func (r *PipelineRunRepo) ListUnfinishedRuns(ctx context.Context) ([]PipelineRunRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var rows []PipelineRunRow
	err := retryBusy(func() error {
		rows = nil
		return r.db.WithContext(ctx).
			Where("status IN ?", []string{PipelineRunPending, PipelineRunRunning}).
			Order("created_at ASC").Find(&rows).Error
	})
	return rows, err
}

// CreateAttempt inserts a step attempt for a run in the scope.
func (r *PipelineRunRepo) CreateAttempt(ctx context.Context, sc serverutil.Scope, row *PipelineStepAttemptRow) error {
	if err := r.ok(); err != nil {
		return err
	}
	if row == nil || strings.TrimSpace(row.ID) == "" || row.RunID == "" {
		return errors.New("create pipeline attempt: id and run id are required")
	}
	if _, err := r.GetRun(ctx, sc, row.RunID); err != nil {
		return fmt.Errorf("create pipeline attempt: %w", err)
	}
	row.TenantID, row.ScopeID = sc.TenantID, sc.ScopeID
	if row.Status == "" {
		row.Status = "running"
	}
	return retryBusy(func() error { return r.db.WithContext(ctx).Create(row).Error })
}

// UpdateAttempt saves every mutable field of an attempt in the scope.
func (r *PipelineRunRepo) UpdateAttempt(ctx context.Context, sc serverutil.Scope, row *PipelineStepAttemptRow) error {
	if err := r.ok(); err != nil {
		return err
	}
	if row == nil {
		return errors.New("update pipeline attempt: nil row")
	}
	var affected int64
	err := retryBusy(func() error {
		res := r.db.WithContext(ctx).Model(&PipelineStepAttemptRow{}).
			Where("tenant_id = ? AND scope_id = ? AND id = ?", sc.TenantID, sc.ScopeID, row.ID).
			Select("*").Omit("id", "run_id", "tenant_id", "scope_id", "step_index", "attempt", "created_at").Updates(row)
		affected = res.RowsAffected
		return res.Error
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrPipelineRunNotFound
	}
	return nil
}

// ListAttempts lists a run's attempts in step then attempt order.
func (r *PipelineRunRepo) ListAttempts(ctx context.Context, sc serverutil.Scope, runID string) ([]PipelineStepAttemptRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var rows []PipelineStepAttemptRow
	err := retryBusy(func() error {
		rows = nil
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND scope_id = ? AND run_id = ?", sc.TenantID, sc.ScopeID, strings.TrimSpace(runID)).
			Order("step_index ASC, attempt ASC").Find(&rows).Error
	})
	return rows, err
}

// ListAttemptsForStep lists one step's attempts of a run in attempt order.
// Fan-out children share their parent's run ID, so reading only their step
// keeps each child's read proportional to its own attempts.
func (r *PipelineRunRepo) ListAttemptsForStep(ctx context.Context, sc serverutil.Scope, runID string, stepIndex int) ([]PipelineStepAttemptRow, error) {
	if err := r.ok(); err != nil {
		return nil, err
	}
	var rows []PipelineStepAttemptRow
	err := retryBusy(func() error {
		rows = nil
		return r.db.WithContext(ctx).
			Where("tenant_id = ? AND scope_id = ? AND run_id = ? AND step_index = ?", sc.TenantID, sc.ScopeID, strings.TrimSpace(runID), stepIndex).
			Order("attempt ASC").Find(&rows).Error
	})
	return rows, err
}
