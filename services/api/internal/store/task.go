package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Task struct {
	ID                  string  `json:"id"`
	ProjectID           *string `json:"projectId"`
	SeriesID            *string `json:"seriesId"`
	OccurrenceDate      *string `json:"occurrenceDate"`
	Title               string  `json:"title"`
	DueDate             *string `json:"dueDate"`
	DueTime             *string `json:"dueTime"`
	Priority            string  `json:"priority"`
	Notes               *string `json:"notes"`
	Status              string  `json:"status"`
	CompletedAt         *string `json:"completedAt"`
	RecurrenceRule      string  `json:"recurrenceRule"`
	RecurrenceUntil     *string `json:"recurrenceUntil"`
	RecurrenceAnchorDay *int64  `json:"recurrenceAnchorDay"`
	Version             int     `json:"version"`
	DeletedAt           *string `json:"deletedAt"`
	Source              string  `json:"source"`
	CreatedSource       string  `json:"createdSource"`
	CredentialName      *string `json:"credentialName"`
	CreatedAt           string  `json:"createdAt"`
	UpdatedAt           string  `json:"updatedAt"`
	ChangeSeq           int64   `json:"-"`
}

type NewTask struct {
	ProjectID       *string
	SeriesID        *string
	OccurrenceDate  *string
	Title           string
	DueDate         *string
	DueTime         *string
	Priority        string
	Notes           *string
	RecurrenceRule  string
	RecurrenceUntil *string
	AnchorDay       *int64
	Source          string
	CredentialID    *string
	CredentialName  *string
}

type TaskUpdate struct {
	Title           string
	ProjectID       *string
	SeriesID        *string
	OccurrenceDate  *string
	DueDate         *string
	DueTime         *string
	Priority        string
	Notes           *string
	RecurrenceRule  string
	RecurrenceUntil *string
	AnchorDay       *int64
	Source          string
	CredentialID    *string
	CredentialName  *string
}

type TaskListQuery struct {
	Scope     string
	Status    string
	ProjectID *string
	Today     string
	NowTime   string
	Limit     int
	Offset    int
}

const taskColumns = `id, project_id, series_id, occurrence_date, title, due_date, due_time,
	priority, notes, status, completed_at, recurrence_rule, recurrence_until, recurrence_anchor_day, version,
	deleted_at, source, created_source, credential_name_snapshot, created_at, updated_at, change_seq`

func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	item, err := scanTask(s.db.QueryRowContext(ctx,
		"SELECT "+taskColumns+" FROM task WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("get task: %w", err)
	}
	return item, nil
}

func (s *Store) CreateTask(ctx context.Context, input NewTask, now time.Time) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, fmt.Errorf("begin create task: %w", err)
	}
	defer tx.Rollback()

	if input.SeriesID != nil && input.OccurrenceDate != nil {
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM task WHERE series_id = ? AND occurrence_date = ? AND deleted_at IS NULL`,
			*input.SeriesID, *input.OccurrenceDate).Scan(&count); err != nil {
			return Task{}, fmt.Errorf("check series occurrence: %w", err)
		}
		if count > 0 {
			return Task{}, ErrSeriesOccurrence
		}
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	id, err := newID()
	if err != nil {
		return Task{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO task (id, project_id, series_id, occurrence_date, title, due_date, due_time,
			priority, notes, status, completed_at, recurrence_rule, recurrence_until, recurrence_anchor_day, version,
			deleted_at, source, created_source, credential_id, credential_name_snapshot,
			created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', NULL, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.ProjectID, input.SeriesID, input.OccurrenceDate, input.Title,
		input.DueDate, input.DueTime, input.Priority, input.Notes,
		input.RecurrenceRule, input.RecurrenceUntil, input.AnchorDay,
		input.Source, input.Source, input.CredentialID, input.CredentialName, timestamp, timestamp, seq); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return Task{}, ErrInvalidProject
		}
		return Task{}, fmt.Errorf("insert task: %w", err)
	}
	item, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit create task: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateTask(ctx context.Context, id string, version int, input TaskUpdate, now time.Time) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, fmt.Errorf("begin update task: %w", err)
	}
	defer tx.Rollback()

	current, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if current.DeletedAt != nil {
		return Task{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	if input.SeriesID != nil && input.OccurrenceDate != nil {
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM task
			 WHERE series_id = ? AND occurrence_date = ? AND deleted_at IS NULL AND id <> ?`,
			*input.SeriesID, *input.OccurrenceDate, id).Scan(&count); err != nil {
			return Task{}, fmt.Errorf("check series occurrence: %w", err)
		}
		if count > 0 {
			return current, ErrSeriesOccurrence
		}
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE task SET title = ?, project_id = ?, series_id = ?, occurrence_date = ?,
			due_date = ?, due_time = ?, priority = ?, notes = ?, recurrence_rule = ?,
			recurrence_until = ?, recurrence_anchor_day = ?, source = ?,
			credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		input.Title, input.ProjectID, input.SeriesID, input.OccurrenceDate,
		input.DueDate, input.DueTime, input.Priority, input.Notes, input.RecurrenceRule,
		input.RecurrenceUntil, input.AnchorDay, input.Source,
		input.CredentialID, input.CredentialName, storeTime(now), seq, id, version); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return Task{}, ErrInvalidProject
		}
		return Task{}, fmt.Errorf("update task: %w", err)
	}
	updated, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit update task: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteTask(ctx context.Context, id string, version int, now time.Time) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, fmt.Errorf("begin delete task: %w", err)
	}
	defer tx.Rollback()

	current, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if current.DeletedAt != nil {
		return Task{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE task SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`,
		timestamp, timestamp, seq, id, version); err != nil {
		return Task{}, fmt.Errorf("delete task: %w", err)
	}
	updated, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit delete task: %w", err)
	}
	return updated, nil
}

// CompleteTask 在 active 且版本匹配时完成并最多生成一个下一次实例；
// 已完成任务重放返回首次结果，不校验版本、不再生成。
func (s *Store) CompleteTask(ctx context.Context, id string, version int, source string, credentialID, credentialName *string, now time.Time) (Task, *Task, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, nil, false, fmt.Errorf("begin complete task: %w", err)
	}
	defer tx.Rollback()

	current, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, nil, false, err
	}
	if current.DeletedAt != nil {
		return Task{}, nil, false, ErrGone
	}
	if current.Status == "completed" {
		next, err := nextSeriesTask(ctx, tx, current)
		if err != nil {
			return Task{}, nil, false, err
		}
		return current, next, true, nil
	}
	if current.Version != version {
		return current, nil, false, ErrVersionConflict
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, nil, false, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE task SET status = 'completed', completed_at = ?, source = ?,
			credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		timestamp, source, credentialID, credentialName, timestamp, seq, id, version); err != nil {
		return Task{}, nil, false, fmt.Errorf("complete task: %w", err)
	}

	var next *Task
	if current.RecurrenceRule != "none" && current.SeriesID != nil && current.OccurrenceDate != nil {
		nextDate, ok, err := nextOccurrenceDate(ctx, tx, current)
		if err != nil {
			return Task{}, nil, false, err
		}
		if ok {
			existing, err := findSeriesOccurrence(ctx, tx, *current.SeriesID, nextDate)
			if err != nil {
				return Task{}, nil, false, err
			}
			if existing != nil {
				next = existing
			} else {
				seq, err := allocateChangeSeq(ctx, tx)
				if err != nil {
					return Task{}, nil, false, err
				}
				newTaskID, err := newID()
				if err != nil {
					return Task{}, nil, false, err
				}
				if _, err := tx.ExecContext(ctx,
					`INSERT INTO task (id, project_id, series_id, occurrence_date, title, due_date, due_time,
						priority, notes, status, completed_at, recurrence_rule, recurrence_until, recurrence_anchor_day, version,
						deleted_at, source, created_source, credential_id, credential_name_snapshot,
						created_at, updated_at, change_seq)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', NULL, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
					newTaskID, current.ProjectID, current.SeriesID, nextDate, current.Title,
					nextDate, current.DueTime, current.Priority, current.Notes,
					current.RecurrenceRule, current.RecurrenceUntil, current.RecurrenceAnchorDay,
					source, source, credentialID, credentialName, timestamp, timestamp, seq); err != nil {
					return Task{}, nil, false, fmt.Errorf("insert next occurrence: %w", err)
				}
				created, err := getTaskTx(ctx, tx, newTaskID)
				if err != nil {
					return Task{}, nil, false, err
				}
				next = &created
			}
		}
	}

	updated, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, nil, false, fmt.Errorf("commit complete task: %w", err)
	}
	return updated, next, false, nil
}

func (s *Store) ReopenTask(ctx context.Context, id string, version int, source string, credentialID, credentialName *string, now time.Time) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, fmt.Errorf("begin reopen task: %w", err)
	}
	defer tx.Rollback()

	current, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if current.DeletedAt != nil {
		return Task{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	if current.Status == "active" {
		return current, nil
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE task SET status = 'active', completed_at = NULL, source = ?,
			credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		source, credentialID, credentialName, timestamp, seq, id, version); err != nil {
		return Task{}, fmt.Errorf("reopen task: %w", err)
	}
	updated, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit reopen task: %w", err)
	}
	return updated, nil
}

// SyncUpdateTask 用于同步推送的全量替换，并处理 active/completed 状态迁移。
// 完成时按 CompleteTask 同一规则生成下一实例；恢复只清空 completedAt，不删除已生成实例。
func (s *Store) SyncUpdateTask(ctx context.Context, id string, version int, input TaskUpdate, status string, completedAt *string, source string, credentialID, credentialName *string, now time.Time) (Task, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, fmt.Errorf("begin sync update task: %w", err)
	}
	defer tx.Rollback()

	current, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if current.DeletedAt != nil {
		return Task{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	if input.SeriesID != nil && input.OccurrenceDate != nil {
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM task
			 WHERE series_id = ? AND occurrence_date = ? AND deleted_at IS NULL AND id <> ?`,
			*input.SeriesID, *input.OccurrenceDate, id).Scan(&count); err != nil {
			return Task{}, fmt.Errorf("check series occurrence: %w", err)
		}
		if count > 0 {
			return current, ErrSeriesOccurrence
		}
	}

	var completedValue any
	if status == "completed" {
		if completedAt == nil {
			return current, fmt.Errorf("completedAt is required for completed status")
		}
		completedValue = *completedAt
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Task{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE task SET title = ?, project_id = ?, series_id = ?, occurrence_date = ?,
			due_date = ?, due_time = ?, priority = ?, notes = ?, recurrence_rule = ?,
			recurrence_until = ?, recurrence_anchor_day = ?, source = ?,
			credential_id = ?, credential_name_snapshot = ?,
			status = ?, completed_at = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		input.Title, input.ProjectID, input.SeriesID, input.OccurrenceDate,
		input.DueDate, input.DueTime, input.Priority, input.Notes, input.RecurrenceRule,
		input.RecurrenceUntil, input.AnchorDay, source, credentialID, credentialName,
		status, completedValue, timestamp, seq, id, version); err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return Task{}, ErrInvalidProject
		}
		return Task{}, fmt.Errorf("sync update task: %w", err)
	}

	if current.Status == "active" && status == "completed" {
		updated, err := getTaskTx(ctx, tx, id)
		if err != nil {
			return Task{}, err
		}
		if updated.RecurrenceRule != "none" && updated.SeriesID != nil && updated.OccurrenceDate != nil {
			nextDate, ok, err := nextOccurrenceDate(ctx, tx, updated)
			if err != nil {
				return Task{}, err
			}
			if ok {
				existing, err := findSeriesOccurrence(ctx, tx, *updated.SeriesID, nextDate)
				if err != nil {
					return Task{}, err
				}
				if existing == nil {
					nextSeq, err := allocateChangeSeq(ctx, tx)
					if err != nil {
						return Task{}, err
					}
					newTaskID, err := newID()
					if err != nil {
						return Task{}, err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT INTO task (id, project_id, series_id, occurrence_date, title, due_date, due_time,
							priority, notes, status, completed_at, recurrence_rule, recurrence_until, recurrence_anchor_day, version,
							deleted_at, source, created_source, credential_id, credential_name_snapshot,
							created_at, updated_at, change_seq)
						 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', NULL, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
						newTaskID, updated.ProjectID, updated.SeriesID, nextDate, updated.Title,
						nextDate, updated.DueTime, updated.Priority, updated.Notes,
						updated.RecurrenceRule, updated.RecurrenceUntil, updated.RecurrenceAnchorDay,
						source, source, credentialID, credentialName, timestamp, timestamp, nextSeq); err != nil {
						return Task{}, fmt.Errorf("insert next occurrence: %w", err)
					}
				}
			}
		}
	}

	updated, err := getTaskTx(ctx, tx, id)
	if err != nil {
		return Task{}, err
	}
	if err := tx.Commit(); err != nil {
		return Task{}, fmt.Errorf("commit sync update task: %w", err)
	}
	return updated, nil
}

func (s *Store) ListTasks(ctx context.Context, query TaskListQuery) ([]Task, error) {
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	status := query.Status
	if query.Scope == "completed" {
		status = "completed"
	}
	conditions = append(conditions, "status = ?")
	args = append(args, status)

	overdueExpr := `(due_date < ? OR (due_date = ? AND due_time IS NOT NULL AND due_time < ?))`
	overdueArgs := []any{query.Today, query.Today, query.NowTime}

	switch query.Scope {
	case "today":
		conditions = append(conditions, "due_date = ?")
		args = append(args, query.Today)
	case "due":
		conditions = append(conditions, "("+overdueExpr+" OR due_date = ?)")
		args = append(args, overdueArgs...)
		args = append(args, query.Today)
	case "overdue":
		conditions = append(conditions, overdueExpr)
		args = append(args, overdueArgs...)
	case "inbox":
		conditions = append(conditions, "project_id IS NULL")
	case "project":
		if query.ProjectID == nil {
			return []Task{}, nil
		}
		conditions = append(conditions, "project_id = ?")
		args = append(args, *query.ProjectID)
	case "all":
	case "completed":
	default:
		return []Task{}, nil
	}

	order := `due_date IS NULL ASC, due_date ASC,
		CASE priority WHEN 'high' THEN 0 WHEN 'medium' THEN 1 WHEN 'low' THEN 2 ELSE 3 END ASC,
		created_at ASC, id ASC`
	if query.Scope == "due" {
		order = `CASE WHEN ` + overdueExpr + ` THEN 0 ELSE 1 END ASC, ` + order
		args = append(args, overdueArgs...)
	}

	sqlQuery := "SELECT " + taskColumns + " FROM task WHERE " + strings.Join(conditions, " AND ") +
		" ORDER BY " + order + " LIMIT ? OFFSET ?"
	args = append(args, query.Limit, query.Offset)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	items := make([]Task, 0)
	for rows.Next() {
		item, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func nextOccurrenceDate(ctx context.Context, tx *sql.Tx, task Task) (string, bool, error) {
	current, err := time.Parse("2006-01-02", *task.OccurrenceDate)
	if err != nil {
		return "", false, fmt.Errorf("parse occurrence date: %w", err)
	}

	var next time.Time
	switch task.RecurrenceRule {
	case "daily":
		next = current.AddDate(0, 0, 1)
	case "weekly":
		next = current.AddDate(0, 0, 7)
	case "monthly":
		anchorDay := 0
		if task.RecurrenceAnchorDay != nil {
			anchorDay = int(*task.RecurrenceAnchorDay)
		} else {
			anchorDay, err = seriesAnchorDay(ctx, tx, *task.SeriesID)
			if err != nil {
				return "", false, err
			}
		}
		firstOfNext := time.Date(current.Year(), current.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		lastDay := time.Date(firstOfNext.Year(), firstOfNext.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		day := anchorDay
		if day > lastDay {
			day = lastDay
		}
		next = time.Date(firstOfNext.Year(), firstOfNext.Month(), day, 0, 0, 0, 0, time.UTC)
	default:
		return "", false, nil
	}

	nextDate := next.Format("2006-01-02")
	if task.RecurrenceUntil != nil && nextDate > *task.RecurrenceUntil {
		return "", false, nil
	}
	return nextDate, true, nil
}

// seriesAnchorDay 取序列最早实例的日号作为每月锚点；历史行（含软删）保留锚点。
func seriesAnchorDay(ctx context.Context, tx *sql.Tx, seriesID string) (int, error) {
	var first string
	err := tx.QueryRowContext(ctx,
		`SELECT occurrence_date FROM task
		 WHERE series_id = ? AND occurrence_date IS NOT NULL
		 ORDER BY occurrence_date ASC LIMIT 1`, seriesID).Scan(&first)
	if err != nil {
		return 0, fmt.Errorf("query series anchor: %w", err)
	}
	parsed, err := time.Parse("2006-01-02", first)
	if err != nil {
		return 0, fmt.Errorf("parse series anchor: %w", err)
	}
	return parsed.Day(), nil
}

func findSeriesOccurrence(ctx context.Context, tx *sql.Tx, seriesID, occurrenceDate string) (*Task, error) {
	item, err := scanTask(tx.QueryRowContext(ctx,
		"SELECT "+taskColumns+` FROM task
		 WHERE series_id = ? AND occurrence_date = ? AND deleted_at IS NULL`,
		seriesID, occurrenceDate))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find series occurrence: %w", err)
	}
	return &item, nil
}

func nextSeriesTask(ctx context.Context, tx *sql.Tx, task Task) (*Task, error) {
	if task.SeriesID == nil || task.OccurrenceDate == nil {
		return nil, nil
	}
	item, err := scanTask(tx.QueryRowContext(ctx,
		"SELECT "+taskColumns+` FROM task
		 WHERE series_id = ? AND deleted_at IS NULL AND occurrence_date > ?
		 ORDER BY occurrence_date ASC LIMIT 1`,
		*task.SeriesID, *task.OccurrenceDate))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query next series task: %w", err)
	}
	return &item, nil
}

func getTaskTx(ctx context.Context, tx *sql.Tx, id string) (Task, error) {
	item, err := scanTask(tx.QueryRowContext(ctx,
		"SELECT "+taskColumns+" FROM task WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, fmt.Errorf("get task: %w", err)
	}
	return item, nil
}

func scanTask(row rowScanner) (Task, error) {
	var item Task
	var projectID, seriesID, occurrenceDate, dueDate, dueTime, notes,
		completedAt, recurrenceUntil, deletedAt, credentialName sql.NullString
	var anchorDay sql.NullInt64
	if err := row.Scan(
		&item.ID, &projectID, &seriesID, &occurrenceDate, &item.Title, &dueDate, &dueTime,
		&item.Priority, &notes, &item.Status, &completedAt, &item.RecurrenceRule,
		&recurrenceUntil, &anchorDay, &item.Version, &deletedAt, &item.Source, &item.CreatedSource,
		&credentialName, &item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq,
	); err != nil {
		return Task{}, err
	}
	item.ProjectID = nullString(projectID)
	item.SeriesID = nullString(seriesID)
	item.OccurrenceDate = nullString(occurrenceDate)
	item.DueDate = nullString(dueDate)
	item.DueTime = nullString(dueTime)
	item.Notes = nullString(notes)
	item.CompletedAt = nullString(completedAt)
	item.RecurrenceUntil = nullString(recurrenceUntil)
	if anchorDay.Valid {
		item.RecurrenceAnchorDay = &anchorDay.Int64
	}
	item.DeletedAt = nullString(deletedAt)
	item.CredentialName = nullString(credentialName)
	return item, nil
}
