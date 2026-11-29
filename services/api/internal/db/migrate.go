package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SchemaVersion 对应 db/0001_init.up.sql 的版本，记录在 SQLite 的 PRAGMA user_version。
const SchemaVersion = 1

// Migrate 执行冻结的 0001_init.up.sql。整个脚本在一个事务内完成，
// 成功后写入 user_version，重复执行直接跳过。
func Migrate(ctx context.Context, database *sql.DB, migrationsDir string) error {
	path := filepath.Join(migrationsDir, "0001_init.up.sql")
	script, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read migration %s: %w", path, err)
	}

	conn, err := database.Conn(ctx)
	if err != nil {
		return fmt.Errorf("acquire migration connection: %w", err)
	}
	defer conn.Close()

	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version == SchemaVersion {
		return nil
	}
	if version > SchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, SchemaVersion)
	}

	var tableCount int
	if err := conn.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'owner'").Scan(&tableCount); err != nil {
		return fmt.Errorf("inspect existing schema: %w", err)
	}
	if tableCount > 0 {
		return fmt.Errorf("database already has tables but user_version is %d; refusing to re-apply 0001_init.up.sql", version)
	}

	statements, err := splitStatements(string(script))
	if err != nil {
		return fmt.Errorf("parse migration %s: %w", path, err)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration transaction: %w", err)
	}
	defer tx.Rollback()

	for i, statement := range statements {
		// 外键已在连接 DSN 上开启，PRAGMA foreign_keys 在事务内无效，跳过。
		if isForeignKeysPragma(statement) {
			continue
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("apply migration statement %d: %w", i+1, err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion)); err != nil {
		return fmt.Errorf("record schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}

func isForeignKeysPragma(statement string) bool {
	normalized := strings.ToUpper(strings.Join(strings.Fields(statement), " "))
	return strings.HasPrefix(normalized, "PRAGMA FOREIGN_KEYS")
}

// splitStatements 按分号拆分 SQL 脚本，忽略字符串、标识符与注释中的分号。
func splitStatements(script string) ([]string, error) {
	var statements []string
	var buf strings.Builder
	var quote byte

	for i := 0; i < len(script); {
		c := script[i]
		switch {
		case quote != 0:
			buf.WriteByte(c)
			if c == quote {
				if i+1 < len(script) && script[i+1] == quote {
					buf.WriteByte(script[i+1])
					i += 2
					continue
				}
				quote = 0
			}
			i++
		case c == '\'' || c == '"':
			quote = c
			buf.WriteByte(c)
			i++
		case c == '-' && i+1 < len(script) && script[i+1] == '-':
			for i < len(script) && script[i] != '\n' {
				i++
			}
			buf.WriteByte('\n')
		case c == '/' && i+1 < len(script) && script[i+1] == '*':
			i += 2
			for i+1 < len(script) && !(script[i] == '*' && script[i+1] == '/') {
				i++
			}
			i += 2
			buf.WriteByte(' ')
		case c == ';':
			if statement := strings.TrimSpace(buf.String()); statement != "" {
				statements = append(statements, statement)
			}
			buf.Reset()
			i++
		default:
			buf.WriteByte(c)
			i++
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated string literal")
	}
	if statement := strings.TrimSpace(buf.String()); statement != "" {
		statements = append(statements, statement)
	}
	return statements, nil
}
