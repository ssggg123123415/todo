package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"modernc.org/sqlite"
)

// BusinessTables 是参与备份、恢复与 JSON 导出的业务表；顺序即恢复写入顺序（满足外键）。
var BusinessTables = []string{
	"workspace",
	"project",
	"task",
	"ledger_entry",
	"finance_config",
	"budget",
	"meal_record",
	"workout_record",
	"weight_record",
	"health_goal",
	"module_setting",
}

// restoreClearTables 是恢复前的清空顺序（先子后父，满足外键）。
var restoreClearTables = []string{
	"task",
	"project",
	"workspace",
	"ledger_entry",
	"budget",
	"finance_config",
	"meal_record",
	"workout_record",
	"weight_record",
	"health_goal",
	"module_setting",
}

// credentialReferencingTables 是带 mcp 凭据引用与来源列的业务表。
var credentialReferencingTables = []string{
	"task", "ledger_entry", "meal_record", "workout_record", "weight_record",
}

const maxChangeSeqQuery = `SELECT COALESCE(MAX(seq), 0) FROM (
	SELECT MAX(change_seq) AS seq FROM main.workspace
	UNION ALL SELECT MAX(change_seq) FROM main.project
	UNION ALL SELECT MAX(change_seq) FROM main.task
	UNION ALL SELECT MAX(change_seq) FROM main.ledger_entry
	UNION ALL SELECT MAX(change_seq) FROM main.finance_config
	UNION ALL SELECT MAX(change_seq) FROM main.budget
	UNION ALL SELECT MAX(change_seq) FROM main.meal_record
	UNION ALL SELECT MAX(change_seq) FROM main.workout_record
	UNION ALL SELECT MAX(change_seq) FROM main.weight_record
	UNION ALL SELECT MAX(change_seq) FROM main.health_goal
	UNION ALL SELECT MAX(change_seq) FROM main.module_setting
)`

type BackupRecord struct {
	ID                  string `json:"id"`
	FileName            string `json:"fileName"`
	Kind                string `json:"kind"`
	SizeBytes           int64  `json:"sizeBytes"`
	BackupFormatVersion int    `json:"backupFormatVersion"`
	SchemaVersion       int    `json:"schemaVersion"`
	Container           string `json:"container"`
	CreatedAt           string `json:"createdAt"`
}

type BackupConfig struct {
	Directory         string
	PreviousDirectory *string
	UpdatedAt         string
}

type Job struct {
	ID             string
	Kind           string
	State          string
	Progress       int
	BackupID       *string
	ResultBackupID *string
	ErrorCode      *string
	ErrorMessage   *string
	CreatedAt      string
	FinishedAt     *string
}

// EnsureBackupConfig 读取备份目录配置；不存在时写入默认目录。
func (s *Store) EnsureBackupConfig(ctx context.Context, defaultDir string, now time.Time) (BackupConfig, error) {
	cfg, err := s.BackupConfig(ctx)
	if err == nil {
		return cfg, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return BackupConfig{}, err
	}
	timestamp := formatTime(now)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO backup_config (id, directory, previous_directory, updated_at)
		 VALUES ('owner', ?, NULL, ?)`, defaultDir, timestamp); err != nil {
		// 并发初始化时回读已有行。
		if cfg, readErr := s.BackupConfig(ctx); readErr == nil {
			return cfg, nil
		}
		return BackupConfig{}, fmt.Errorf("insert backup config: %w", err)
	}
	return BackupConfig{Directory: defaultDir, UpdatedAt: timestamp}, nil
}

func (s *Store) BackupConfig(ctx context.Context) (BackupConfig, error) {
	var cfg BackupConfig
	var previous sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT directory, previous_directory, updated_at FROM backup_config WHERE id = 'owner'`).
		Scan(&cfg.Directory, &previous, &cfg.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BackupConfig{}, ErrNotFound
	}
	if err != nil {
		return BackupConfig{}, fmt.Errorf("read backup config: %w", err)
	}
	cfg.PreviousDirectory = nullString(previous)
	return cfg, nil
}

// UpdateBackupConfig 修改备份目录，旧目录记入 previous_directory。
func (s *Store) UpdateBackupConfig(ctx context.Context, directory string, now time.Time) (BackupConfig, error) {
	current, err := s.BackupConfig(ctx)
	if err != nil {
		return BackupConfig{}, err
	}
	timestamp := formatTime(now)
	if _, err := s.db.ExecContext(ctx,
		`UPDATE backup_config SET directory = ?, previous_directory = ?, updated_at = ? WHERE id = 'owner'`,
		directory, current.Directory, timestamp); err != nil {
		return BackupConfig{}, fmt.Errorf("update backup config: %w", err)
	}
	return BackupConfig{Directory: directory, PreviousDirectory: &current.Directory, UpdatedAt: timestamp}, nil
}

func (s *Store) CreateBackupRecord(ctx context.Context, rec BackupRecord) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO backup_record (id, file_name, kind, size_bytes, backup_format_version,
			schema_version, container, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.FileName, rec.Kind, rec.SizeBytes, rec.BackupFormatVersion,
		rec.SchemaVersion, rec.Container, rec.CreatedAt); err != nil {
		return fmt.Errorf("insert backup record: %w", err)
	}
	return nil
}

func (s *Store) ListBackupRecords(ctx context.Context) ([]BackupRecord, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, file_name, kind, size_bytes, backup_format_version, schema_version,
			container, created_at
		 FROM backup_record ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list backup records: %w", err)
	}
	defer rows.Close()

	items := make([]BackupRecord, 0)
	for rows.Next() {
		var rec BackupRecord
		if err := rows.Scan(&rec.ID, &rec.FileName, &rec.Kind, &rec.SizeBytes,
			&rec.BackupFormatVersion, &rec.SchemaVersion, &rec.Container, &rec.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan backup record: %w", err)
		}
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate backup records: %w", err)
	}
	return items, nil
}

func (s *Store) GetBackupRecord(ctx context.Context, id string) (BackupRecord, error) {
	var rec BackupRecord
	err := s.db.QueryRowContext(ctx,
		`SELECT id, file_name, kind, size_bytes, backup_format_version, schema_version,
			container, created_at
		 FROM backup_record WHERE id = ?`, id).
		Scan(&rec.ID, &rec.FileName, &rec.Kind, &rec.SizeBytes, &rec.BackupFormatVersion,
			&rec.SchemaVersion, &rec.Container, &rec.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return BackupRecord{}, ErrNotFound
	}
	if err != nil {
		return BackupRecord{}, fmt.Errorf("get backup record: %w", err)
	}
	return rec, nil
}

func (s *Store) CreateJob(ctx context.Context, job Job) error {
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO job (id, kind, state, progress, backup_id, result_backup_id,
			error_code, error_message, created_at, finished_at)
		 VALUES (?, ?, ?, ?, ?, ?, NULL, NULL, ?, NULL)`,
		job.ID, job.Kind, job.State, job.Progress, job.BackupID, job.ResultBackupID,
		job.CreatedAt); err != nil {
		return fmt.Errorf("insert job: %w", err)
	}
	return nil
}

// FinishJob 把任务置为终态并记录结果与错误。
func (s *Store) FinishJob(ctx context.Context, id, state string, progress int, resultBackupID *string, errorCode, errorMessage *string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE job SET state = ?, progress = ?, result_backup_id = ?, error_code = ?,
			error_message = ?, finished_at = ? WHERE id = ?`,
		state, progress, resultBackupID, errorCode, errorMessage, formatTime(now), id); err != nil {
		return fmt.Errorf("finish job: %w", err)
	}
	return nil
}

func (s *Store) GetJob(ctx context.Context, id string) (Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx,
		`SELECT id, kind, state, progress, backup_id, result_backup_id, error_code,
			error_message, created_at, finished_at FROM job WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	if err != nil {
		return Job{}, err
	}
	return job, nil
}

func (s *Store) ListJobs(ctx context.Context, kind, state string, limit int) ([]Job, error) {
	query := `SELECT id, kind, state, progress, backup_id, result_backup_id, error_code,
		error_message, created_at, finished_at FROM job`
	args := make([]any, 0, 3)
	clauses := make([]string, 0, 2)
	if kind != "" {
		clauses = append(clauses, "kind = ?")
		args = append(args, kind)
	}
	if state != "" {
		clauses = append(clauses, "state = ?")
		args = append(args, state)
	}
	if len(clauses) > 0 {
		query += " WHERE " + clauses[0]
		for _, clause := range clauses[1:] {
			query += " AND " + clause
		}
	}
	query += " ORDER BY created_at DESC, id DESC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	items := make([]Job, 0)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate jobs: %w", err)
	}
	return items, nil
}

// RunningRestoreJob 返回当前运行中的恢复任务，用作恢复标记。
func (s *Store) RunningRestoreJob(ctx context.Context) (*Job, error) {
	job, err := scanJob(s.db.QueryRowContext(ctx,
		`SELECT id, kind, state, progress, backup_id, result_backup_id, error_code,
			error_message, created_at, finished_at
		 FROM job WHERE kind = 'restore' AND state = 'running' LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func scanJob(row rowScanner) (Job, error) {
	var job Job
	var backupID, resultBackupID, errorCode, errorMessage, finishedAt sql.NullString
	if err := row.Scan(&job.ID, &job.Kind, &job.State, &job.Progress, &backupID,
		&resultBackupID, &errorCode, &errorMessage, &job.CreatedAt, &finishedAt); err != nil {
		return Job{}, err
	}
	job.BackupID = nullString(backupID)
	job.ResultBackupID = nullString(resultBackupID)
	job.ErrorCode = nullString(errorCode)
	job.ErrorMessage = nullString(errorMessage)
	job.FinishedAt = nullString(finishedAt)
	return job, nil
}

// SnapshotTo 使用 SQLite 在线备份 API 生成一致快照，不复制文件字节。
func (s *Store) SnapshotTo(ctx context.Context, destPath string) error {
	abs, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("resolve snapshot path: %w", err)
	}
	if err := os.Remove(abs); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale snapshot: %w", err)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire backup connection: %w", err)
	}
	defer conn.Close()

	return conn.Raw(func(driverConn any) error {
		backuper, ok := driverConn.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("sqlite driver does not expose the online backup API")
		}
		backup, err := backuper.NewBackup("file:" + filepath.ToSlash(abs))
		if err != nil {
			return fmt.Errorf("start sqlite backup: %w", err)
		}
		finished := false
		defer func() {
			if !finished {
				_ = backup.Finish()
			}
		}()
		for {
			more, err := backup.Step(-1)
			if err != nil {
				return fmt.Errorf("copy database pages: %w", err)
			}
			if !more {
				break
			}
		}
		if err := backup.Finish(); err != nil {
			return fmt.Errorf("finish sqlite backup: %w", err)
		}
		finished = true
		return nil
	})
}

// SanitizeBackupFile 在备份副本中移除密码、会话、MCP 凭据、设备绑定与备份/任务元数据，
// 并清理业务行的凭据引用，避免恢复时因凭据不在当前库而违反外键。
func SanitizeBackupFile(path string) error {
	database, err := openAuxDB(path)
	if err != nil {
		return err
	}
	defer database.Close()

	statements := make([]string, 0, len(credentialReferencingTables)+10)
	for _, table := range credentialReferencingTables {
		statements = append(statements, `UPDATE `+table+` SET
			credential_id = NULL,
			credential_name_snapshot = NULL,
			source = CASE WHEN source = 'mcp' THEN 'web' ELSE source END,
			created_source = CASE WHEN created_source = 'mcp' THEN 'web' ELSE created_source END
			WHERE credential_id IS NOT NULL`)
	}
	statements = append(statements,
		`DELETE FROM mcp_scope`,
		`DELETE FROM mcp_action`,
		`DELETE FROM mcp_credential`,
		`DELETE FROM session`,
		`DELETE FROM device_binding`,
		`DELETE FROM job`,
		`DELETE FROM backup_record`,
		`DELETE FROM backup_config`,
		`DELETE FROM idempotency_record`,
		`UPDATE owner SET password_hash = '', password_algo = ''`,
	)
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("sanitize backup file: %w", err)
		}
	}
	return nil
}

// BackupTableNames 返回备份库中的全部用户表，用于 manifest.tables。
func BackupTableNames(path string) ([]string, error) {
	database, err := openAuxDB(path)
	if err != nil {
		return nil, err
	}
	defer database.Close()

	rows, err := database.Query(
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list backup tables: %w", err)
	}
	defer rows.Close()

	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan backup table: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// SchemaVersionOf 读取数据库文件的 PRAGMA user_version。
func SchemaVersionOf(path string) (int, error) {
	database, err := openAuxDB(path)
	if err != nil {
		return 0, err
	}
	defer database.Close()

	var version int
	if err := database.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("read backup schema version: %w", err)
	}
	return version, nil
}

func openAuxDB(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	database, err := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+
		"?_pragma=foreign_keys(0)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("open auxiliary database: %w", err)
	}
	database.SetMaxOpenConns(1)
	if err := database.Ping(); err != nil {
		database.Close()
		return nil, fmt.Errorf("ping auxiliary database: %w", err)
	}
	return database, nil
}

// RestoreBusinessData 在一个事务内用备份库覆盖全部业务表；成功时同步纪元加 1。
func (s *Store) RestoreBusinessData(ctx context.Context, sourcePath string, bumpEpoch bool) error {
	abs, err := filepath.Abs(sourcePath)
	if err != nil {
		return fmt.Errorf("resolve restore source: %w", err)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire restore connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS restored", filepath.ToSlash(abs)); err != nil {
		return fmt.Errorf("attach backup database: %w", err)
	}
	detached := false
	defer func() {
		if !detached {
			_, _ = conn.ExecContext(context.Background(), "DETACH DATABASE restored")
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin restore transaction: %w", err)
	}
	defer tx.Rollback()

	for _, table := range restoreClearTables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM main."+table); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}
	for _, table := range BusinessTables {
		if _, err := tx.ExecContext(ctx, "INSERT INTO main."+table+" SELECT * FROM restored."+table); err != nil {
			return fmt.Errorf("copy %s: %w", table, err)
		}
	}

	var maxSeq int64
	if err := tx.QueryRowContext(ctx, maxChangeSeqQuery).Scan(&maxSeq); err != nil {
		return fmt.Errorf("read restored change seq: %w", err)
	}
	if maxSeq > 0 {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sync_counter SET value = CASE WHEN value < ? THEN ? ELSE value END WHERE id = 1`,
			maxSeq, maxSeq); err != nil {
			return fmt.Errorf("raise sync counter after restore: %w", err)
		}
	}
	if bumpEpoch {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sync_counter SET epoch = epoch + 1 WHERE id = 1`); err != nil {
			return fmt.Errorf("bump sync epoch after restore: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit restore transaction: %w", err)
	}
	if _, err := conn.ExecContext(context.Background(), "DETACH DATABASE restored"); err != nil {
		return fmt.Errorf("detach backup database: %w", err)
	}
	detached = true
	return nil
}

// ExportSnapshot 导出业务表数据，列名保持数据库原样；不包含表之外的任何内容。
func (s *Store) ExportSnapshot(ctx context.Context) (map[string][]map[string]any, error) {
	result := make(map[string][]map[string]any, len(BusinessTables))
	for _, table := range BusinessTables {
		rows, err := s.db.QueryContext(ctx, "SELECT * FROM "+table)
		if err != nil {
			return nil, fmt.Errorf("export %s: %w", table, err)
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("export %s columns: %w", table, err)
		}
		items := make([]map[string]any, 0)
		for rows.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := rows.Scan(pointers...); err != nil {
				rows.Close()
				return nil, fmt.Errorf("scan %s: %w", table, err)
			}
			item := make(map[string]any, len(columns))
			for i, column := range columns {
				if raw, ok := values[i].([]byte); ok {
					item[column] = string(raw)
				} else {
					item[column] = values[i]
				}
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("iterate %s: %w", table, err)
		}
		rows.Close()
		result[table] = items
	}
	return result, nil
}
