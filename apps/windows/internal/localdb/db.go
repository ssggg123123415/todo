// Package localdb 管理 Windows 客户端本地 SQLite：D-4 离线队列、本地幂等与同步元数据。
package localdb

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const timeFormat = time.RFC3339Nano

// reminderTimeFormat 固定宽度，保证 due_at 文本比较与时间顺序一致。
const reminderTimeFormat = "2006-01-02T15:04:05.000000000Z07:00"

// 队列行可持久化的状态；全局六态中的“已同步/离线”没有队列行。
const (
	StatePending    = "pending"
	StateSubmitting = "submitting"
	StateConflict   = "conflict"
	StateFailed     = "failed"
)

// ErrNotFound 表示记录不存在。
var ErrNotFound = errors.New("记录不存在")

// DB 是本地客户端数据库。
type DB struct {
	sql *sql.DB
}

// Open 打开本地库并执行幂等建表。
func Open(path string) (*DB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("创建本地数据目录失败：%w", err)
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("解析本地库路径失败：%w", err)
	}

	dsn := "file:" + filepath.ToSlash(abs) +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)"

	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("打开本地库失败：%w", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)

	if err := database.Ping(); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("连接本地库失败：%w", err)
	}

	if _, err := database.Exec(schemaSQL); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("初始化本地库结构失败：%w", err)
	}
	if err := migrateLegacy(database); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("迁移本地库结构失败：%w", err)
	}
	if err := migrateLocalTasksColumns(database); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("迁移本地任务列失败：%w", err)
	}
	if err := migrateReminderFiredKinds(database); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("迁移提醒去重类型失败：%w", err)
	}

	return &DB{sql: database}, nil
}

// migrateLegacy 将 v1.0 骨架列名迁移到 D-4 v1.1 §九 的最小字段名。
// 新库已按新列名建表，迁移为空操作。
func migrateLegacy(database *sql.DB) error {
	renames := []struct {
		table string
		old   string
		new   string
	}{
		{"sync_queue", "action", "op"},
		{"sync_queue", "attempts", "attempt_count"},
		{"local_idempotency", "response_body", "result_json"},
	}
	for _, rename := range renames {
		hasOld, err := columnExists(database, rename.table, rename.old)
		if err != nil {
			return err
		}
		if !hasOld {
			continue
		}
		hasNew, err := columnExists(database, rename.table, rename.new)
		if err != nil {
			return err
		}
		if hasNew {
			continue
		}
		statement := fmt.Sprintf("ALTER TABLE %s RENAME COLUMN %s TO %s", rename.table, rename.old, rename.new)
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("重命名 %s.%s 失败：%w", rename.table, rename.old, err)
		}
	}
	return migrateLegacySubmittingState(database)
}

// migrateLegacySubmittingState 将旧版 CHECK(state IN ('pending','syncing',...)) 重建为
// D-4 v1.3 的 submitting，并保留队列行与 id 顺序。
func migrateLegacySubmittingState(database *sql.DB) error {
	var definition string
	err := database.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='sync_queue'`).Scan(&definition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.Contains(definition, "'syncing'") {
		return nil
	}

	const legacyTable = "sync_queue_v12_legacy"
	if _, err := database.Exec("DROP TABLE IF EXISTS " + legacyTable); err != nil {
		return err
	}
	if _, err := database.Exec("ALTER TABLE sync_queue RENAME TO " + legacyTable); err != nil {
		return err
	}
	if _, err := database.Exec(schemaSQL); err != nil {
		return err
	}
	copySQL := `
		INSERT INTO sync_queue (
			id, batch_id, client_operation_id, entity_type, op, entity_id, temp_id,
			base_version, origin, payload, state, error_code, error_message,
			conflict_fields, attempt_count, next_retry_at, created_at, updated_at
		)
		SELECT id, batch_id, client_operation_id, entity_type, op, entity_id, temp_id,
			base_version, origin, payload,
			CASE state WHEN 'syncing' THEN 'submitting' ELSE state END,
			error_code, error_message, conflict_fields, attempt_count, next_retry_at,
			created_at, updated_at
		FROM ` + legacyTable
	if _, err := database.Exec(copySQL); err != nil {
		return err
	}
	if _, err := database.Exec("DROP TABLE " + legacyTable); err != nil {
		return err
	}
	// 旧索引随旧表删除，重建 schema 补齐索引。
	_, err = database.Exec(schemaSQL)
	return err
}

// migrateLocalTasksColumns 为旧库补齐任务投影列。
// 新增列必须先可空（或在 DDL 内给默认值），保证旧数据可用。
func migrateLocalTasksColumns(database *sql.DB) error {
	columns := []struct {
		name string
		ddl  string
	}{
		{name: "version", ddl: "version INTEGER"},
		{name: "project_id", ddl: "project_id TEXT"},
		{name: "notes", ddl: "notes TEXT"},
		{name: "recurrence_rule", ddl: "recurrence_rule TEXT NOT NULL DEFAULT 'none'"},
		{name: "recurrence_until", ddl: "recurrence_until TEXT"},
		{name: "series_id", ddl: "series_id TEXT"},
		{name: "completed_at", ddl: "completed_at TEXT"},
	}
	for _, column := range columns {
		exists, err := columnExists(database, "local_tasks", column.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := database.Exec("ALTER TABLE local_tasks ADD COLUMN " + column.ddl); err != nil {
			return err
		}
	}
	return nil
}

// migrateReminderFiredKinds 为旧库补上 skipped 去重类型（AC-FR09-16 停用期间不补弹）。
func migrateReminderFiredKinds(database *sql.DB) error {
	var definition string
	err := database.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name='reminder_fired'`).Scan(&definition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.Contains(definition, "'skipped'") {
		return nil
	}

	const legacyTable = "reminder_fired_legacy"
	if _, err := database.Exec("DROP TABLE IF EXISTS " + legacyTable); err != nil {
		return err
	}
	if _, err := database.Exec("ALTER TABLE reminder_fired RENAME TO " + legacyTable); err != nil {
		return err
	}
	if _, err := database.Exec(schemaSQL); err != nil {
		return err
	}
	if _, err := database.Exec(`
		INSERT INTO reminder_fired (task_id, due_at, occurrence, fired_at, kind)
		SELECT task_id, due_at, occurrence, fired_at, kind FROM ` + legacyTable); err != nil {
		return err
	}
	if _, err := database.Exec("DROP TABLE " + legacyTable); err != nil {
		return err
	}
	_, err = database.Exec(schemaSQL)
	return err
}

func columnExists(database *sql.DB, table, column string) (bool, error) {
	rows, err := database.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid        int
			name       string
			kind       string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultV, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Close 关闭数据库。
func (d *DB) Close() error {
	if d == nil || d.sql == nil {
		return nil
	}
	return d.sql.Close()
}

// Operation 是 sync_queue 的一行，字段对应 openapi SyncOperation。
type Operation struct {
	ID                int64
	BatchID           string
	ClientOperationID string
	EntityType        string
	Action            string
	EntityID          string
	TempID            string
	BaseVersion       *int64
	Origin            string
	Payload           json.RawMessage
	State             string
	ErrorCode         string
	ErrorMessage      string
	ConflictFields    json.RawMessage
	Attempts          int
	NextRetryAt       *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Enqueue 写入一条离线操作。DB CHECK 约束按 D-4 校验关键语义。
func (d *DB) Enqueue(ctx context.Context, op Operation) (int64, error) {
	if strings.TrimSpace(op.BatchID) == "" {
		return 0, fmt.Errorf("batchId 不能为空")
	}
	if strings.TrimSpace(op.ClientOperationID) == "" {
		return 0, fmt.Errorf("clientOperationId 不能为空")
	}
	if strings.TrimSpace(op.EntityType) == "" || strings.TrimSpace(op.Action) == "" {
		return 0, fmt.Errorf("entityType 与 action 不能为空")
	}

	now := time.Now().UTC()
	if op.CreatedAt.IsZero() {
		op.CreatedAt = now
	}
	if op.UpdatedAt.IsZero() {
		op.UpdatedAt = now
	}
	if op.State == "" {
		op.State = StatePending
	}
	if op.Action == "delete" && len(op.Payload) > 0 {
		return 0, fmt.Errorf("delete 不能携带 payload")
	}
	if op.Action != "delete" && len(op.Payload) == 0 {
		return 0, fmt.Errorf("create/update 必须携带 payload")
	}

	result, err := d.sql.ExecContext(ctx, `
		INSERT INTO sync_queue (
			batch_id, client_operation_id, entity_type, op, entity_id, temp_id,
			base_version, origin, payload, state, error_code, error_message,
			conflict_fields, attempt_count, next_retry_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		op.BatchID,
		op.ClientOperationID,
		op.EntityType,
		op.Action,
		op.EntityID,
		op.TempID,
		nullableInt64(op.BaseVersion),
		nullableString(op.Origin),
		nullableJSON(op.Payload),
		op.State,
		nullableString(op.ErrorCode),
		nullableString(op.ErrorMessage),
		nullableJSON(op.ConflictFields),
		op.Attempts,
		nullableTime(op.NextRetryAt),
		op.CreatedAt.UTC().Format(timeFormat),
		op.UpdatedAt.UTC().Format(timeFormat),
	)
	if err != nil {
		return 0, fmt.Errorf("写入同步队列失败：%w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("读取队列自增 id 失败：%w", err)
	}
	return id, nil
}

// Stats 是队列按状态统计。
type Stats struct {
	Total   int            `json:"total"`
	ByState map[string]int `json:"byState"`
}

// QueueStats 返回队列统计。
func (d *DB) QueueStats(ctx context.Context) (Stats, error) {
	stats := Stats{ByState: map[string]int{
		StatePending:    0,
		StateSubmitting: 0,
		StateConflict:   0,
		StateFailed:     0,
	}}

	rows, err := d.sql.QueryContext(ctx, `SELECT state, COUNT(*) FROM sync_queue GROUP BY state`)
	if err != nil {
		return stats, fmt.Errorf("统计同步队列失败：%w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var state string
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			return stats, fmt.Errorf("读取队列统计失败：%w", err)
		}
		stats.ByState[state] = count
		stats.Total += count
	}
	if err := rows.Err(); err != nil {
		return stats, fmt.Errorf("遍历队列统计失败：%w", err)
	}
	return stats, nil
}

// PendingCount 返回队列总行数，用于退出确认。
func (d *DB) PendingCount(ctx context.Context) (int, error) {
	var count int
	if err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_queue`).Scan(&count); err != nil {
		return 0, fmt.Errorf("统计待同步操作失败：%w", err)
	}
	return count, nil
}

const operationColumns = `id, COALESCE(batch_id,''), client_operation_id, entity_type, op, entity_id,
	COALESCE(temp_id,''), base_version, COALESCE(origin,''), payload, state,
	error_code, error_message, conflict_fields, attempt_count, next_retry_at, created_at, updated_at`

// ListQueue 按入队顺序分页读取队列。
func (d *DB) ListQueue(ctx context.Context, limit, offset int) ([]Operation, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}

	var total int
	if err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM sync_queue`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("统计队列总数失败：%w", err)
	}

	rows, err := d.sql.QueryContext(ctx, `
		SELECT `+operationColumns+`
		FROM sync_queue
		ORDER BY id ASC
		LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("读取同步队列失败：%w", err)
	}
	defer rows.Close()

	items := make([]Operation, 0, limit)
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, op)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("遍历同步队列失败：%w", err)
	}
	return items, total, nil
}

// PendingOperations 按入队顺序读取待提交操作（state=pending）。
func (d *DB) PendingOperations(ctx context.Context, limit int) ([]Operation, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.sql.QueryContext(ctx, `
		SELECT `+operationColumns+`
		FROM sync_queue
		WHERE state = ?
		ORDER BY id ASC
		LIMIT ?`, StatePending, limit)
	if err != nil {
		return nil, fmt.Errorf("读取待提交队列失败：%w", err)
	}
	defer rows.Close()

	items := make([]Operation, 0, limit)
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, op)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历待提交队列失败：%w", err)
	}
	return items, nil
}

// MarkSubmitting 把一批行标记为提交中。
func (d *DB) MarkSubmitting(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC().Format(timeFormat)
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启提交状态事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sync_queue SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
			StateSubmitting, now, id, StatePending,
		); err != nil {
			return fmt.Errorf("标记提交中失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交状态事务失败：%w", err)
	}
	return nil
}

// ResetSubmitting 在引擎启动或推送失败后把提交中的行放回待提交，避免卡死。
func (d *DB) ResetSubmitting(ctx context.Context) (int, error) {
	result, err := d.sql.ExecContext(ctx,
		`UPDATE sync_queue SET state = ?, updated_at = ? WHERE state = ?`,
		StatePending, time.Now().UTC().Format(timeFormat), StateSubmitting,
	)
	if err != nil {
		return 0, fmt.Errorf("重置提交中队列失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取重置行数失败：%w", err)
	}
	return int(affected), nil
}

// DeleteOperation 从队列移除已成功或已放弃的操作。
func (d *DB) DeleteOperation(ctx context.Context, id int64) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM sync_queue WHERE id = ?`, id); err != nil {
		return fmt.Errorf("移除队列行失败：%w", err)
	}
	return nil
}

// PendingOperationForEntity 查询某实体尚未提交的指定动作；用于撤销未提交的 create 或避免重复 delete。
func (d *DB) PendingOperationForEntity(ctx context.Context, entityType, entityID, action string) (Operation, bool, error) {
	row := d.sql.QueryRowContext(ctx, `
		SELECT `+operationColumns+`
		FROM sync_queue
		WHERE entity_type = ? AND entity_id = ? AND op = ? AND state IN (?, ?)
		ORDER BY id ASC
		LIMIT 1`, entityType, entityID, action, StatePending, StateSubmitting)
	op, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, false, nil
	}
	if err != nil {
		return Operation{}, false, err
	}
	return op, true, nil
}

// OperationByClientOperationID 按 clientOperationId 查询队列行；用于提交重试幂等（GAP-01 W3）。
func (d *DB) OperationByClientOperationID(ctx context.Context, clientOperationID string) (Operation, bool, error) {
	clientOperationID = strings.TrimSpace(clientOperationID)
	if clientOperationID == "" {
		return Operation{}, false, nil
	}
	row := d.sql.QueryRowContext(ctx, `
		SELECT `+operationColumns+`
		FROM sync_queue
		WHERE client_operation_id = ?
		LIMIT 1`, clientOperationID)
	op, err := scanOperation(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, false, nil
	}
	if err != nil {
		return Operation{}, false, err
	}
	return op, true, nil
}

// ApplyIDMapping 用服务端正式 id 回填本地任务与依赖该临时 id 的队列行。
func (d *DB) ApplyIDMapping(ctx context.Context, entityType, tempID, entityID string, version *int64) error {
	if tempID == "" || entityID == "" || tempID == entityID {
		return nil
	}
	now := time.Now().UTC().Format(timeFormat)
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启 id 回填事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if entityType == "task" {
		if version != nil {
			if _, err := tx.ExecContext(ctx,
				`UPDATE local_tasks SET task_id = ?, version = ?, updated_at = ? WHERE task_id = ?`,
				entityID, *version, now, tempID,
			); err != nil {
				return fmt.Errorf("回填本地任务 id 失败：%w", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx,
				`UPDATE local_tasks SET task_id = ?, updated_at = ? WHERE task_id = ?`,
				entityID, now, tempID,
			); err != nil {
				return fmt.Errorf("回填本地任务 id 失败：%w", err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE reminder_tasks SET task_id = ? WHERE task_id = ?`, entityID, tempID,
		); err != nil {
			return fmt.Errorf("回填提醒任务 id 失败：%w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE reminder_fired SET task_id = ? WHERE task_id = ?`, entityID, tempID,
		); err != nil {
			return fmt.Errorf("回填提醒去重 id 失败：%w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_queue SET entity_id = ?, updated_at = ? WHERE entity_id = ? AND op <> 'create'`,
		entityID, now, tempID,
	); err != nil {
		return fmt.Errorf("回填队列临时 id 失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交 id 回填失败：%w", err)
	}
	return nil
}

// RebaseConflict 按“保留本地”处理冲突：用服务端最新版本重定基并放回待提交。
func (d *DB) RebaseConflict(ctx context.Context, id int64, baseVersion int64) error {
	result, err := d.sql.ExecContext(ctx, `
		UPDATE sync_queue
		SET base_version = ?, state = ?, error_code = NULL, error_message = NULL,
		    conflict_fields = NULL, next_retry_at = NULL, updated_at = ?
		WHERE id = ? AND state = ?`,
		baseVersion, StatePending, time.Now().UTC().Format(timeFormat), id, StateConflict,
	)
	if err != nil {
		return fmt.Errorf("重定基冲突操作失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取重定基行数失败：%w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// SetLocalTaskVersion 记录服务端返回的最新版本，供后续 update/delete 作为 baseVersion。
func (d *DB) SetLocalTaskVersion(ctx context.Context, taskID string, version int64) error {
	_, err := d.sql.ExecContext(ctx,
		`UPDATE local_tasks SET version = ?, updated_at = ? WHERE task_id = ?`,
		version, time.Now().UTC().Format(timeFormat), taskID,
	)
	if err != nil {
		return fmt.Errorf("更新本地任务版本失败：%w", err)
	}
	return nil
}

// PullChange 是拉取到的一条变更，entity 保留原始 JSON。
type PullChange struct {
	EntityType string
	EntityID   string
	Op         string
	ChangeSeq  int64
	Version    *int64
	Entity     json.RawMessage
}

type taskEntity struct {
	ID              string  `json:"id"`
	Title           string  `json:"title"`
	DueDate         *string `json:"dueDate"`
	DueTime         *string `json:"dueTime"`
	Priority        string  `json:"priority"`
	ProjectID       *string `json:"projectId"`
	Notes           *string `json:"notes"`
	RecurrenceRule  string  `json:"recurrenceRule"`
	RecurrenceUntil *string `json:"recurrenceUntil"`
	SeriesID        *string `json:"seriesId"`
	Status          string  `json:"status"`
	CompletedAt     *string `json:"completedAt"`
	UpdatedAt       string  `json:"updatedAt"`
	Version         *int64  `json:"version"`
}

// ApplyPullChange 把服务端变更落到本地投影；遇到墓碑时保留本地待同步操作并标记已删除。
func (d *DB) ApplyPullChange(ctx context.Context, change PullChange, location *time.Location) error {
	switch change.EntityType {
	case "moduleSetting":
		return d.applyModuleSettingChange(ctx, change)
	case "task":
	default:
		return nil
	}
	if location == nil {
		location = time.UTC
	}
	if change.Op == "delete" {
		return d.applyTaskTombstone(ctx, change.EntityID)
	}
	if len(change.Entity) == 0 {
		return nil
	}
	var entity taskEntity
	if err := json.Unmarshal(change.Entity, &entity); err != nil {
		return fmt.Errorf("解析拉取任务失败：%w", err)
	}
	taskID := strings.TrimSpace(entity.ID)
	if taskID == "" {
		taskID = change.EntityID
	}
	if taskID == "" {
		return nil
	}
	status := entity.Status
	switch status {
	case ReminderStatusActive, ReminderStatusCompleted, ReminderStatusDeleted:
	default:
		status = ReminderStatusActive
	}
	version := entity.Version
	if version == nil {
		version = change.Version
	}
	updatedAt := time.Now().UTC()
	if parsed, err := time.Parse(time.RFC3339Nano, entity.UpdatedAt); err == nil {
		updatedAt = parsed.UTC()
	}
	dueDate, dueTime := "", ""
	if entity.DueDate != nil {
		dueDate = *entity.DueDate
	}
	if entity.DueTime != nil {
		dueTime = *entity.DueTime
	}
	priority := strings.TrimSpace(entity.Priority)
	if priority == "" {
		priority = "none"
	}
	recurrenceRule := strings.TrimSpace(entity.RecurrenceRule)
	if recurrenceRule == "" {
		recurrenceRule = "none"
	}
	if err := d.UpsertLocalTask(ctx, LocalTask{
		TaskID: taskID, Title: entity.Title, DueDate: dueDate, DueTime: dueTime,
		Priority: priority, ProjectID: entity.ProjectID, Notes: entity.Notes,
		RecurrenceRule: recurrenceRule, RecurrenceUntil: entity.RecurrenceUntil,
		SeriesID: entity.SeriesID, CompletedAt: entity.CompletedAt,
		Status: status, Version: version, UpdatedAt: updatedAt,
	}); err != nil {
		return err
	}
	return d.syncReminderFromTask(ctx, taskID, entity.Title, dueDate, dueTime, status, location)
}

// applyModuleSettingChange 把 /sync 拉取的模块开关写入本地投影。
// delete 或 enabled 为 null 时清除该行，表示服务端没有可用状态。
func (d *DB) applyModuleSettingChange(ctx context.Context, change PullChange) error {
	module := strings.TrimSpace(change.EntityID)
	var entity struct {
		Module    string `json:"module"`
		Enabled   *bool  `json:"enabled"`
		UpdatedAt string `json:"updatedAt"`
	}
	if len(change.Entity) > 0 {
		if err := json.Unmarshal(change.Entity, &entity); err != nil {
			return fmt.Errorf("解析拉取模块开关失败：%w", err)
		}
		if entity.Module != "" {
			module = strings.TrimSpace(entity.Module)
		}
	}
	if module == "" {
		return nil
	}
	if change.Op == "delete" || entity.Enabled == nil {
		return d.DeleteLocalModule(ctx, module)
	}
	updatedAt := time.Now().UTC()
	if parsed, err := time.Parse(time.RFC3339Nano, entity.UpdatedAt); err == nil {
		updatedAt = parsed.UTC()
	}
	return d.UpsertLocalModule(ctx, module, *entity.Enabled, updatedAt)
}

/* ---------- 本地模块状态投影 ---------- */

// LocalModule 是模块开关的本地投影；不属于 D-4 三个同步表。
type LocalModule struct {
	Module    string
	Enabled   bool
	UpdatedAt time.Time
}

// UpsertLocalModule 写入或更新模块开关。
func (d *DB) UpsertLocalModule(ctx context.Context, module string, enabled bool, updatedAt time.Time) error {
	module = strings.TrimSpace(module)
	switch module {
	case "tasks", "finance", "health":
	default:
		return nil
	}
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO local_modules (module, enabled, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(module) DO UPDATE SET
			enabled = excluded.enabled,
			updated_at = excluded.updated_at`,
		module, boolToInt(enabled), updatedAt.UTC().Format(timeFormat),
	)
	if err != nil {
		return fmt.Errorf("写入本地模块状态失败：%w", err)
	}
	return nil
}

// DeleteLocalModule 清除模块开关投影。
func (d *DB) DeleteLocalModule(ctx context.Context, module string) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM local_modules WHERE module = ?`, module); err != nil {
		return fmt.Errorf("删除本地模块状态失败：%w", err)
	}
	return nil
}

// ListLocalModules 返回最近一次同步得到的模块开关状态。
func (d *DB) ListLocalModules(ctx context.Context) ([]LocalModule, error) {
	rows, err := d.sql.QueryContext(ctx,
		`SELECT module, enabled, updated_at FROM local_modules ORDER BY module ASC`)
	if err != nil {
		return nil, fmt.Errorf("读取本地模块状态失败：%w", err)
	}
	defer rows.Close()

	var items []LocalModule
	for rows.Next() {
		var item LocalModule
		var enabled int
		var updatedAt string
		if err := rows.Scan(&item.Module, &enabled, &updatedAt); err != nil {
			return nil, fmt.Errorf("读取本地模块状态失败：%w", err)
		}
		item.Enabled = enabled == 1
		item.UpdatedAt = parseTimeValue(updatedAt)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历本地模块状态失败：%w", err)
	}
	return items, nil
}

// ModuleEnabled 返回模块开关；known=false 表示本地尚无该模块状态。
func (d *DB) ModuleEnabled(ctx context.Context, module string) (bool, bool, error) {
	var enabled int
	err := d.sql.QueryRowContext(ctx,
		`SELECT enabled FROM local_modules WHERE module = ?`, module).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("读取本地模块状态失败：%w", err)
	}
	return enabled == 1, true, nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// applyTaskTombstone 处理删除变更：本地标已删除；若存在待同步操作则保留并标记“记录已删除”。
func (d *DB) applyTaskTombstone(ctx context.Context, taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return nil
	}
	now := time.Now().UTC().Format(reminderTimeFormat)
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启墓碑事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`UPDATE local_tasks SET status = ?, updated_at = ? WHERE task_id = ?`,
		ReminderStatusDeleted, now, taskID,
	); err != nil {
		return fmt.Errorf("标记本地任务已删除失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE reminder_tasks SET status = ?, updated_at = ? WHERE task_id = ?`,
		ReminderStatusDeleted, now, taskID,
	); err != nil {
		return fmt.Errorf("标记提醒任务已删除失败：%w", err)
	}
	// 墓碑与本地待同步操作相遇：保留操作，但标记“记录已删除”，不静默丢弃。
	if _, err := tx.ExecContext(ctx, `
		UPDATE sync_queue
		SET state = ?, error_code = 'GONE', error_message = '记录已删除', updated_at = ?
		WHERE entity_type = 'task' AND entity_id = ?
		  AND state IN (?, ?, ?)`,
		StateFailed, now, taskID, StatePending, StateSubmitting, StateConflict,
	); err != nil {
		return fmt.Errorf("标记队列墓碑失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交墓碑事务失败：%w", err)
	}
	return nil
}

func (d *DB) syncReminderFromTask(ctx context.Context, taskID, title, dueDate, dueTime, status string, location *time.Location) error {
	if status != ReminderStatusActive {
		result, err := d.sql.ExecContext(ctx,
			`UPDATE reminder_tasks SET status = ?, updated_at = ? WHERE task_id = ?`,
			status, time.Now().UTC().Format(reminderTimeFormat), taskID,
		)
		if err != nil {
			return fmt.Errorf("更新提醒任务状态失败：%w", err)
		}
		if affected, err := result.RowsAffected(); err == nil && affected > 0 {
			return nil
		}
		return nil
	}
	if dueDate == "" || dueTime == "" {
		// 服务端移除提醒时间后，本地不再保留过期提醒。
		return d.DeleteReminderTask(ctx, taskID)
	}
	dueAt, err := time.ParseInLocation("2006-01-02 15:04", dueDate+" "+dueTime, location)
	if err != nil {
		return nil
	}
	return d.UpsertReminderTask(ctx, ReminderTask{
		TaskID: taskID, Title: title, DueAt: dueAt.UTC(), Status: ReminderStatusActive,
	})
}

type scanner interface {
	Scan(dest ...any) error
}

func scanOperation(row scanner) (Operation, error) {
	var op Operation
	var baseVersion, attempts sql.NullInt64
	var origin, payload, errorCode, errorMessage, conflictFields, nextRetryAt sql.NullString
	var createdAt, updatedAt string

	if err := row.Scan(
		&op.ID,
		&op.BatchID,
		&op.ClientOperationID,
		&op.EntityType,
		&op.Action,
		&op.EntityID,
		&op.TempID,
		&baseVersion,
		&origin,
		&payload,
		&op.State,
		&errorCode,
		&errorMessage,
		&conflictFields,
		&attempts,
		&nextRetryAt,
		&createdAt,
		&updatedAt,
	); err != nil {
		return op, fmt.Errorf("读取队列行失败：%w", err)
	}

	if baseVersion.Valid {
		value := baseVersion.Int64
		op.BaseVersion = &value
	}
	op.Origin = origin.String
	if payload.Valid && payload.String != "" {
		op.Payload = json.RawMessage(payload.String)
	}
	op.ErrorCode = errorCode.String
	op.ErrorMessage = errorMessage.String
	if conflictFields.Valid && conflictFields.String != "" {
		op.ConflictFields = json.RawMessage(conflictFields.String)
	}
	op.Attempts = int(attempts.Int64)
	op.NextRetryAt = parseTime(nextRetryAt)
	op.CreatedAt = parseTimeValue(createdAt)
	op.UpdatedAt = parseTimeValue(updatedAt)
	return op, nil
}

// SetOperationState 更新队列行状态与错误信息。
func (d *DB) SetOperationState(ctx context.Context, id int64, state, errorCode, errorMessage string, conflictFields []byte) error {
	switch state {
	case StatePending, StateSubmitting, StateConflict, StateFailed:
	default:
		return fmt.Errorf("非法队列状态：%s", state)
	}

	result, err := d.sql.ExecContext(ctx, `
		UPDATE sync_queue
		SET state = ?, error_code = ?, error_message = ?, conflict_fields = ?, updated_at = ?
		WHERE id = ?`,
		state,
		nullableString(errorCode),
		nullableString(errorMessage),
		nullableJSON(conflictFields),
		time.Now().UTC().Format(timeFormat),
		id,
	)
	if err != nil {
		return fmt.Errorf("更新队列状态失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取更新结果失败：%w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// RetryFailed 将同步失败的行重新置为待提交（D-4 §四“编辑后重试”）。
// 骨架阶段没有同步引擎，重试只重置本地状态与错误信息。
func (d *DB) RetryFailed(ctx context.Context) (int, error) {
	result, err := d.sql.ExecContext(ctx, `
		UPDATE sync_queue
		SET state = ?, error_code = NULL, error_message = NULL, conflict_fields = NULL,
		    next_retry_at = NULL, updated_at = ?
		WHERE state = ?`,
		StatePending,
		time.Now().UTC().Format(timeFormat),
		StateFailed,
	)
	if err != nil {
		return 0, fmt.Errorf("重置失败队列失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("读取重试行数失败：%w", err)
	}
	return int(affected), nil
}

// Meta 是本地同步游标与纪元。
type Meta struct {
	PullSeq      int64
	Epoch        int64
	LastSyncedAt *time.Time
}

// Meta 读取同步元数据。
func (d *DB) Meta(ctx context.Context) (Meta, error) {
	var meta Meta
	var lastSyncedAt sql.NullString
	err := d.sql.QueryRowContext(ctx,
		`SELECT pull_seq, sync_epoch, last_synced_at FROM sync_meta WHERE id = 1`,
	).Scan(&meta.PullSeq, &meta.Epoch, &lastSyncedAt)
	if err != nil {
		return meta, fmt.Errorf("读取同步元数据失败：%w", err)
	}
	meta.LastSyncedAt = parseTime(lastSyncedAt)
	return meta, nil
}

// SetMeta 覆盖同步游标与纪元。
func (d *DB) SetMeta(ctx context.Context, pullSeq, epoch int64, lastSyncedAt *time.Time) error {
	if pullSeq < 0 || epoch < 0 {
		return fmt.Errorf("pullSeq 与 epoch 不能为负数")
	}
	_, err := d.sql.ExecContext(ctx,
		`UPDATE sync_meta SET pull_seq = ?, sync_epoch = ?, last_synced_at = ? WHERE id = 1`,
		pullSeq, epoch, nullableTime(lastSyncedAt),
	)
	if err != nil {
		return fmt.Errorf("更新同步元数据失败：%w", err)
	}
	return nil
}

// ResetForEpoch 按 D-4 §2.1 处理纪元变化：清空队列、游标归零、保留新纪元。
func (d *DB) ResetForEpoch(ctx context.Context, epoch int64) error {
	if epoch < 0 {
		return fmt.Errorf("epoch 不能为负数")
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启纪元重置事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_queue`); err != nil {
		return fmt.Errorf("清空同步队列失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sync_meta SET pull_seq = 0, sync_epoch = ?, last_synced_at = NULL WHERE id = 1`, epoch,
	); err != nil {
		return fmt.Errorf("重置同步游标失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交纪元重置失败：%w", err)
	}
	return nil
}

// IdempotencyRecord 是本地非 sync 写接口的幂等结果。
type IdempotencyRecord struct {
	Scope           string
	ClientRequestID string
	ResponseStatus  int
	ResultJSON      string
	CreatedAt       time.Time
}

// GetIdempotency 读取幂等记录；不存在返回 ErrNotFound。
func (d *DB) GetIdempotency(ctx context.Context, scope, clientRequestID string) (IdempotencyRecord, error) {
	var record IdempotencyRecord
	var createdAt string
	err := d.sql.QueryRowContext(ctx, `
		SELECT scope, client_request_id, response_status, result_json, created_at
		FROM local_idempotency WHERE scope = ? AND client_request_id = ?`,
		scope, clientRequestID,
	).Scan(&record.Scope, &record.ClientRequestID, &record.ResponseStatus, &record.ResultJSON, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return record, ErrNotFound
	}
	if err != nil {
		return record, fmt.Errorf("读取幂等记录失败：%w", err)
	}
	record.CreatedAt = parseTimeValue(createdAt)
	return record, nil
}

// PutIdempotency 保证同键首次结果不变，返回实际生效记录与是否新建。
func (d *DB) PutIdempotency(ctx context.Context, record IdempotencyRecord) (IdempotencyRecord, bool, error) {
	if strings.TrimSpace(record.Scope) == "" || strings.TrimSpace(record.ClientRequestID) == "" {
		return IdempotencyRecord{}, false, fmt.Errorf("scope 与 clientRequestId 不能为空")
	}
	if record.ResponseStatus < 100 || record.ResponseStatus > 599 {
		return IdempotencyRecord{}, false, fmt.Errorf("responseStatus 非法")
	}
	now := time.Now().UTC()
	if record.CreatedAt.IsZero() {
		record.CreatedAt = now
	}

	result, err := d.sql.ExecContext(ctx, `
		INSERT INTO local_idempotency (scope, client_request_id, response_status, result_json, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(scope, client_request_id) DO NOTHING`,
		record.Scope, record.ClientRequestID, record.ResponseStatus, record.ResultJSON,
		record.CreatedAt.UTC().Format(timeFormat),
	)
	if err != nil {
		return IdempotencyRecord{}, false, fmt.Errorf("写入幂等记录失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return IdempotencyRecord{}, false, fmt.Errorf("读取幂等写入结果失败：%w", err)
	}

	effective, err := d.GetIdempotency(ctx, record.Scope, record.ClientRequestID)
	if err != nil {
		return IdempotencyRecord{}, false, err
	}
	return effective, affected > 0, nil
}

/* ---------- 本地任务投影 ---------- */

// LocalTask 是 /sync 就绪前的本地任务投影。
type LocalTask struct {
	TaskID          string
	Title           string
	DueDate         string
	DueTime         string
	Priority        string
	ProjectName     string
	ProjectID       *string
	Notes           *string
	RecurrenceRule  string
	RecurrenceUntil *string
	SeriesID        *string
	CompletedAt     *string
	Status          string
	Version         *int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// UpsertLocalTask 写入或更新本地任务。
func (d *DB) UpsertLocalTask(ctx context.Context, task LocalTask) error {
	if strings.TrimSpace(task.TaskID) == "" || strings.TrimSpace(task.Title) == "" {
		return fmt.Errorf("taskId 与 title 不能为空")
	}
	if task.Priority == "" {
		task.Priority = "none"
	}
	if task.Status == "" {
		task.Status = ReminderStatusActive
	}
	if strings.TrimSpace(task.RecurrenceRule) == "" {
		task.RecurrenceRule = "none"
	}
	now := time.Now().UTC()
	if task.CreatedAt.IsZero() {
		task.CreatedAt = now
	}
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = now
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO local_tasks (
			task_id, title, due_date, due_time, priority, project_name, project_id, notes,
			recurrence_rule, recurrence_until, series_id, completed_at, status, version,
			created_at, updated_at
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET
			title = excluded.title,
			due_date = excluded.due_date,
			due_time = excluded.due_time,
			priority = excluded.priority,
			project_name = COALESCE(NULLIF(excluded.project_name, ''), local_tasks.project_name),
			project_id = excluded.project_id,
			notes = excluded.notes,
			recurrence_rule = excluded.recurrence_rule,
			recurrence_until = excluded.recurrence_until,
			series_id = excluded.series_id,
			completed_at = excluded.completed_at,
			status = excluded.status,
			version = COALESCE(excluded.version, local_tasks.version),
			updated_at = excluded.updated_at`,
		task.TaskID, task.Title, nullableString(task.DueDate), nullableString(task.DueTime),
		task.Priority, nullableString(task.ProjectName), nullableStringPtr(task.ProjectID),
		nullableStringPtr(task.Notes), task.RecurrenceRule, nullableStringPtr(task.RecurrenceUntil),
		nullableStringPtr(task.SeriesID), nullableStringPtr(task.CompletedAt), task.Status,
		nullableInt64(task.Version),
		task.CreatedAt.UTC().Format(reminderTimeFormat), task.UpdatedAt.UTC().Format(reminderTimeFormat),
	)
	if err != nil {
		return fmt.Errorf("写入本地任务失败：%w", err)
	}
	return nil
}

// ListLocalTasks 返回本地任务；默认不包含已删除任务。
func (d *DB) ListLocalTasks(ctx context.Context, includeDeleted bool) ([]LocalTask, error) {
	query := `
		SELECT task_id, title, COALESCE(due_date,''), COALESCE(due_time,''), priority,
		       COALESCE(project_name,''), project_id, notes, COALESCE(recurrence_rule,'none'),
		       recurrence_until, series_id, completed_at, status, version, created_at, updated_at
		FROM local_tasks`
	if !includeDeleted {
		query += ` WHERE status <> 'deleted'`
	}
	query += ` ORDER BY status ASC, due_date ASC, due_time ASC, created_at DESC`
	rows, err := d.sql.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("读取本地任务失败：%w", err)
	}
	defer rows.Close()

	var tasks []LocalTask
	for rows.Next() {
		task, err := scanLocalTask(rows)
		if err != nil {
			return nil, fmt.Errorf("读取本地任务失败：%w", err)
		}
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历本地任务失败：%w", err)
	}
	return tasks, nil
}

// GetLocalTask 读取单个本地任务。
func (d *DB) GetLocalTask(ctx context.Context, taskID string) (LocalTask, error) {
	row := d.sql.QueryRowContext(ctx, `
		SELECT task_id, title, COALESCE(due_date,''), COALESCE(due_time,''), priority,
		       COALESCE(project_name,''), project_id, notes, COALESCE(recurrence_rule,'none'),
		       recurrence_until, series_id, completed_at, status, version, created_at, updated_at
		FROM local_tasks WHERE task_id = ?`, taskID)
	task, err := scanLocalTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return task, ErrNotFound
	}
	if err != nil {
		return task, fmt.Errorf("读取本地任务失败：%w", err)
	}
	return task, nil
}

func scanLocalTask(row scanner) (LocalTask, error) {
	var task LocalTask
	var version sql.NullInt64
	var projectID, notes, recurrenceUntil, seriesID, completedAt sql.NullString
	var createdAt, updatedAt string
	if err := row.Scan(&task.TaskID, &task.Title, &task.DueDate, &task.DueTime, &task.Priority,
		&task.ProjectName, &projectID, &notes, &task.RecurrenceRule, &recurrenceUntil, &seriesID,
		&completedAt, &task.Status, &version, &createdAt, &updatedAt); err != nil {
		return task, err
	}
	if version.Valid {
		value := version.Int64
		task.Version = &value
	}
	task.ProjectID = nullStringPtr(projectID)
	task.Notes = nullStringPtr(notes)
	task.RecurrenceUntil = nullStringPtr(recurrenceUntil)
	task.SeriesID = nullStringPtr(seriesID)
	task.CompletedAt = nullStringPtr(completedAt)
	task.CreatedAt = parseTimeValue(createdAt)
	task.UpdatedAt = parseTimeValue(updatedAt)
	return task, nil
}

func nullStringPtr(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

// SetLocalTaskStatus 更新任务状态并同步提醒投影；返回 ErrNotFound 表示任务不存在。
func (d *DB) SetLocalTaskStatus(ctx context.Context, taskID, status string) error {
	return d.SetLocalTaskStatusAndCompleted(ctx, taskID, status, nil)
}

// SetLocalTaskStatusAndCompleted 同时写入完成时间（恢复时传 nil）。
func (d *DB) SetLocalTaskStatusAndCompleted(ctx context.Context, taskID, status string, completedAt *string) error {
	switch status {
	case ReminderStatusActive, ReminderStatusCompleted, ReminderStatusDeleted:
	default:
		return fmt.Errorf("任务状态非法：%s", status)
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启任务状态事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().UTC().Format(reminderTimeFormat)
	result, err := tx.ExecContext(ctx, `
		UPDATE local_tasks SET status = ?, completed_at = ?, updated_at = ? WHERE task_id = ?`,
		status, nullableStringPtr(completedAt), now, taskID,
	)
	if err != nil {
		return fmt.Errorf("更新任务状态失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取任务更新结果失败：%w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE reminder_tasks SET status = ?, updated_at = ? WHERE task_id = ?`,
		status, now, taskID,
	); err != nil {
		return fmt.Errorf("更新提醒任务状态失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交任务状态失败：%w", err)
	}
	return nil
}

/* ---------- 本地提醒投影与去重 ---------- */

// 提醒任务本地状态；提醒状态只存本机（PRD 决策 #3）。
const (
	ReminderStatusActive    = "active"
	ReminderStatusCompleted = "completed"
	ReminderStatusDeleted   = "deleted"
)

// ReminderTask 是提醒调度使用的本地任务投影。
type ReminderTask struct {
	TaskID     string
	Title      string
	DueAt      time.Time
	Occurrence string
	Status     string
	UpdatedAt  time.Time
}

// UpsertReminderTask 写入或更新任务的提醒投影。
func (d *DB) UpsertReminderTask(ctx context.Context, task ReminderTask) error {
	if strings.TrimSpace(task.TaskID) == "" || strings.TrimSpace(task.Title) == "" {
		return fmt.Errorf("taskId 与 title 不能为空")
	}
	if task.DueAt.IsZero() {
		return fmt.Errorf("dueAt 不能为空")
	}
	if task.Status == "" {
		task.Status = ReminderStatusActive
	}
	now := time.Now().UTC()
	if task.UpdatedAt.IsZero() {
		task.UpdatedAt = now
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO reminder_tasks (task_id, title, due_at, occurrence, status, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(task_id) DO UPDATE SET
			title = excluded.title,
			due_at = excluded.due_at,
			occurrence = excluded.occurrence,
			status = excluded.status,
			updated_at = excluded.updated_at`,
		task.TaskID, task.Title, task.DueAt.UTC().Format(reminderTimeFormat),
		task.Occurrence, task.Status, task.UpdatedAt.UTC().Format(reminderTimeFormat),
	)
	if err != nil {
		return fmt.Errorf("写入提醒任务失败：%w", err)
	}
	return nil
}

// SetReminderTaskStatus 更新任务状态；完成或删除后原提醒不再触发。
func (d *DB) SetReminderTaskStatus(ctx context.Context, taskID, status string) error {
	switch status {
	case ReminderStatusActive, ReminderStatusCompleted, ReminderStatusDeleted:
	default:
		return fmt.Errorf("提醒任务状态非法：%s", status)
	}
	result, err := d.sql.ExecContext(ctx, `
		UPDATE reminder_tasks SET status = ?, updated_at = ? WHERE task_id = ?`,
		status, time.Now().UTC().Format(reminderTimeFormat), taskID,
	)
	if err != nil {
		return fmt.Errorf("更新提醒任务状态失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("读取提醒任务更新结果失败：%w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteReminderTask 删除任务投影；去重记录保留，避免重建后重复提醒。
func (d *DB) DeleteReminderTask(ctx context.Context, taskID string) error {
	if _, err := d.sql.ExecContext(ctx, `DELETE FROM reminder_tasks WHERE task_id = ?`, taskID); err != nil {
		return fmt.Errorf("删除提醒任务失败：%w", err)
	}
	return nil
}

// DueReminderCandidates 返回时间窗口内尚未提醒的活跃任务。
func (d *DB) DueReminderCandidates(ctx context.Context, from, to time.Time) ([]ReminderTask, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT t.task_id, t.title, t.due_at, t.occurrence, t.status, t.updated_at
		FROM reminder_tasks t
		WHERE t.status = ?
		  AND t.due_at >= ?
		  AND t.due_at <= ?
		  AND NOT EXISTS (
		      SELECT 1 FROM reminder_fired f
		      WHERE f.task_id = t.task_id AND f.due_at = t.due_at AND f.occurrence = t.occurrence
		  )
		ORDER BY t.due_at ASC, t.task_id ASC`,
		ReminderStatusActive,
		from.UTC().Format(reminderTimeFormat),
		to.UTC().Format(reminderTimeFormat),
	)
	if err != nil {
		return nil, fmt.Errorf("读取提醒候选失败：%w", err)
	}
	defer rows.Close()

	var tasks []ReminderTask
	for rows.Next() {
		var task ReminderTask
		var dueAt, updatedAt string
		if err := rows.Scan(&task.TaskID, &task.Title, &dueAt, &task.Occurrence, &task.Status, &updatedAt); err != nil {
			return nil, fmt.Errorf("读取提醒候选失败：%w", err)
		}
		task.DueAt = parseTimeValue(dueAt)
		task.UpdatedAt = parseTimeValue(updatedAt)
		tasks = append(tasks, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历提醒候选失败：%w", err)
	}
	return tasks, nil
}

// MarkReminderFired 持久化去重键 (taskId, dueAt, occurrence)。
// kind=skipped 表示模块停用期间到期、按 AC-FR09-16 不补弹。
func (d *DB) MarkReminderFired(ctx context.Context, task ReminderTask, kind string) error {
	if kind != "due" && kind != "missed" && kind != "skipped" {
		return fmt.Errorf("提醒类型非法：%s", kind)
	}
	_, err := d.sql.ExecContext(ctx, `
		INSERT INTO reminder_fired (task_id, due_at, occurrence, fired_at, kind)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(task_id, due_at, occurrence) DO NOTHING`,
		task.TaskID, task.DueAt.UTC().Format(reminderTimeFormat), task.Occurrence,
		time.Now().UTC().Format(reminderTimeFormat), kind,
	)
	if err != nil {
		return fmt.Errorf("写入提醒去重记录失败：%w", err)
	}
	return nil
}

// MissedReminderCount 统计最近窗口内已提醒为“错过”的活跃任务数。
func (d *DB) MissedReminderCount(ctx context.Context, since time.Time) (int, error) {
	var count int
	err := d.sql.QueryRowContext(ctx, `
		SELECT COUNT(DISTINCT t.task_id)
		FROM reminder_tasks t
		JOIN reminder_fired f
		  ON f.task_id = t.task_id AND f.due_at = t.due_at AND f.occurrence = t.occurrence
		WHERE t.status = ?
		  AND t.due_at >= ?
		  AND f.kind = 'missed'`,
		ReminderStatusActive,
		since.UTC().Format(reminderTimeFormat),
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("统计错过提醒失败：%w", err)
	}
	return count, nil
}

// NextReminderDue 返回当前时间之后最早的活跃提醒时间。
func (d *DB) NextReminderDue(ctx context.Context, after time.Time) (*time.Time, error) {
	var value sql.NullString
	err := d.sql.QueryRowContext(ctx, `
		SELECT MIN(due_at) FROM reminder_tasks
		WHERE status = ? AND due_at > ?`,
		ReminderStatusActive,
		after.UTC().Format(reminderTimeFormat),
	).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) || !value.Valid || value.String == "" {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取下一次提醒时间失败：%w", err)
	}
	parsed := parseTimeValue(value.String)
	if parsed.IsZero() {
		return nil, nil
	}
	return &parsed, nil
}

func nullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func nullableStringPtr(value *string) any {
	if value == nil || strings.TrimSpace(*value) == "" {
		return nil
	}
	return *value
}

func nullableInt64(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableJSON(value []byte) any {
	if len(value) == 0 {
		return nil
	}
	return string(value)
}

func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(timeFormat)
}

func parseTime(value sql.NullString) *time.Time {
	if !value.Valid || value.String == "" {
		return nil
	}
	parsed, err := time.Parse(timeFormat, value.String)
	if err != nil {
		return nil
	}
	return &parsed
}

func parseTimeValue(value string) time.Time {
	parsed, err := time.Parse(timeFormat, value)
	if err != nil {
		return time.Time{}
	}
	return parsed
}
