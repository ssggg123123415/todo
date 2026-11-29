package store

import (
	"context"
	"fmt"
	"time"
)

type ModuleSetting struct {
	Module    string `json:"module"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updatedAt"`
}

func (s *Store) ListModules(ctx context.Context) ([]ModuleSetting, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT module, enabled, updated_at FROM module_setting ORDER BY module ASC")
	if err != nil {
		return nil, fmt.Errorf("list modules: %w", err)
	}
	defer rows.Close()

	items := make([]ModuleSetting, 0)
	for rows.Next() {
		var item ModuleSetting
		var enabled int
		if err := rows.Scan(&item.Module, &enabled, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.Enabled = enabled == 1
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetModule(ctx context.Context, module string) (ModuleSetting, error) {
	var item ModuleSetting
	var enabled int
	err := s.db.QueryRowContext(ctx,
		"SELECT module, enabled, updated_at FROM module_setting WHERE module = ?", module).
		Scan(&item.Module, &enabled, &item.UpdatedAt)
	if err != nil {
		return ModuleSetting{}, fmt.Errorf("get module: %w", err)
	}
	item.Enabled = enabled == 1
	return item, nil
}

func (s *Store) UpdateModule(ctx context.Context, module string, enabled bool, now time.Time) (ModuleSetting, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ModuleSetting{}, fmt.Errorf("begin update module: %w", err)
	}
	defer tx.Rollback()

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return ModuleSetting{}, err
	}
	flag := 0
	if enabled {
		flag = 1
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		"UPDATE module_setting SET enabled = ?, updated_at = ?, change_seq = ? WHERE module = ?",
		flag, timestamp, seq, module); err != nil {
		return ModuleSetting{}, fmt.Errorf("update module: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ModuleSetting{}, fmt.Errorf("commit module: %w", err)
	}
	return ModuleSetting{Module: module, Enabled: enabled, UpdatedAt: timestamp}, nil
}

// TodayTasks 返回指定日期的活跃任务（今日 + 逾期，逾期在前），并返回全量总数。
func (s *Store) TodayTasks(ctx context.Context, date, nowTime string, limit int) ([]Task, int, error) {
	overdue := `(due_date < ? OR (due_date = ? AND due_time IS NOT NULL AND due_time < ?))`
	where := `deleted_at IS NULL AND status = 'active' AND (` + overdue + ` OR due_date = ?)`
	args := []any{date, date, nowTime, date}

	var total int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM task WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count today tasks: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT "+taskColumns+" FROM task WHERE "+where+
			` ORDER BY CASE WHEN `+overdue+` THEN 0 ELSE 1 END ASC,
			 due_date ASC,
			 CASE priority WHEN 'high' THEN 0 WHEN 'medium' THEN 1 WHEN 'low' THEN 2 ELSE 3 END ASC,
			 created_at ASC, id ASC LIMIT ?`,
		append(args, date, date, nowTime, limit)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list today tasks: %w", err)
	}
	defer rows.Close()

	items := make([]Task, 0)
	for rows.Next() {
		item, err := scanTask(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, rows.Err()
}
