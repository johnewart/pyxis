package store

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RenameScope moves every row of scope from to scope to, in every table with
// a scope_id column, in one transaction. With childSep set, scopes named
// from+childSep+... (a caller's child scopes) move with it:
// from--set-x becomes to--set-x for childSep "--".
//
// Scopes are opaque to llmd; the caller says what a rename means. With
// nothing left under from it does nothing, so running it again is safe. It
// refuses when scope to already has rows, so two histories are never mixed
// by accident. It returns how many rows moved.
func RenameScope(db *gorm.DB, from, to, childSep string) (int64, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" || to == "" {
		return 0, errors.New("rename scope: from and to are required")
	}
	if from == to {
		return 0, nil
	}
	var moved int64
	err := db.Transaction(func(tx *gorm.DB) error {
		tables, err := scopedTables(tx)
		if err != nil {
			return err
		}
		var left int64
		for _, t := range tables {
			var n int64
			q := tx.Table(t).Where("scope_id = ?", from)
			if childSep != "" {
				q = q.Or("substr(scope_id, 1, ?) = ?", len(from+childSep), from+childSep)
			}
			if err := q.Count(&n).Error; err != nil {
				return fmt.Errorf("rename scope: count %s: %w", t, err)
			}
			left += n
		}
		if left == 0 {
			return nil
		}
		for _, t := range tables {
			var n int64
			if err := tx.Table(t).Where("scope_id = ?", to).Count(&n).Error; err != nil {
				return fmt.Errorf("rename scope: count %s: %w", t, err)
			}
			if n > 0 {
				return fmt.Errorf("rename scope: %s already has rows in scope %q", t, to)
			}
		}
		for _, t := range tables {
			res := tx.Exec("UPDATE ? SET scope_id = ? WHERE scope_id = ?", clause.Table{Name: t}, to, from)
			if res.Error != nil {
				return fmt.Errorf("rename scope: update %s: %w", t, res.Error)
			}
			moved += res.RowsAffected
			if childSep == "" {
				continue
			}
			prefix := from + childSep
			res = tx.Exec("UPDATE ? SET scope_id = ? || substr(scope_id, ?) WHERE substr(scope_id, 1, ?) = ?",
				clause.Table{Name: t}, to, len(from)+1, len(prefix), prefix)
			if res.Error != nil {
				return fmt.Errorf("rename scope: update child scopes in %s: %w", t, res.Error)
			}
			moved += res.RowsAffected
		}
		return nil
	})
	return moved, err
}

// scopedTables are the tables with a scope_id column.
func scopedTables(tx *gorm.DB) ([]string, error) {
	m := tx.Migrator()
	tables, err := m.GetTables()
	if err != nil {
		return nil, fmt.Errorf("rename scope: list tables: %w", err)
	}
	var out []string
	for _, t := range tables {
		if m.HasColumn(t, "scope_id") {
			out = append(out, t)
		}
	}
	return out, nil
}
