package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MaxActiveMcpCredentials 是未撤销凭据的上限（D-5 §六）。
const MaxActiveMcpCredentials = 20

var (
	ErrCredentialLimit = errors.New("active credential limit reached")
)

type McpCredential struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Modules       []string `json:"modules"`
	Actions       []string `json:"actions"`
	CreatedAt     string   `json:"createdAt"`
	RevokedAt     *string  `json:"revokedAt"`
	TokenHash     string   `json:"-"`
	OwnerTimezone string   `json:"-"`
}

// CreateMcpCredential 在一个事务内创建凭据并保存模块与动作范围；令牌摘要由调用方生成。
func (s *Store) CreateMcpCredential(ctx context.Context, name string, modules, actions []string, tokenHash string, now time.Time) (McpCredential, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return McpCredential{}, fmt.Errorf("begin create credential: %w", err)
	}
	defer tx.Rollback()

	var active int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM mcp_credential WHERE revoked_at IS NULL").Scan(&active); err != nil {
		return McpCredential{}, fmt.Errorf("count active credentials: %w", err)
	}
	if active >= MaxActiveMcpCredentials {
		return McpCredential{}, ErrCredentialLimit
	}

	id, err := newID()
	if err != nil {
		return McpCredential{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mcp_credential (id, name, token_hash, created_at, revoked_at)
		 VALUES (?, ?, ?, ?, NULL)`,
		id, name, tokenHash, timestamp); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return McpCredential{}, ErrDuplicateName
		}
		return McpCredential{}, fmt.Errorf("insert credential: %w", err)
	}
	for _, module := range modules {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO mcp_scope (credential_id, module) VALUES (?, ?)", id, module); err != nil {
			return McpCredential{}, fmt.Errorf("insert credential scope: %w", err)
		}
	}
	for _, action := range actions {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO mcp_action (credential_id, action) VALUES (?, ?)", id, action); err != nil {
			return McpCredential{}, fmt.Errorf("insert credential action: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return McpCredential{}, fmt.Errorf("commit create credential: %w", err)
	}
	return McpCredential{
		ID:        id,
		Name:      name,
		Modules:   modules,
		Actions:   actions,
		CreatedAt: timestamp,
	}, nil
}

// ListMcpCredentials 返回全部凭据（含已撤销），按创建时间倒序；
// 连接池只有一个连接，范围与动作分两阶段查询，避免遍历 rows 时嵌套查询。
func (s *Store) ListMcpCredentials(ctx context.Context) ([]McpCredential, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, token_hash, created_at, revoked_at
		 FROM mcp_credential ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list credentials: %w", err)
	}
	defer rows.Close()

	items := make([]McpCredential, 0)
	for rows.Next() {
		var item McpCredential
		var revokedAt sql.NullString
		if err := rows.Scan(&item.ID, &item.Name, &item.TokenHash, &item.CreatedAt, &revokedAt); err != nil {
			return nil, err
		}
		item.RevokedAt = nullString(revokedAt)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return s.fillCredentialScopes(ctx, items)
}

// McpCredentialByTokenHash 按摘要查询凭据，包含已撤销记录，供鉴权区分 401 原因。
func (s *Store) McpCredentialByTokenHash(ctx context.Context, tokenHash string) (McpCredential, error) {
	var item McpCredential
	var revokedAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT c.id, c.name, c.token_hash, c.created_at, c.revoked_at, o.timezone
		 FROM mcp_credential c JOIN owner o ON o.id = 'owner'
		 WHERE c.token_hash = ?`, tokenHash).
		Scan(&item.ID, &item.Name, &item.TokenHash, &item.CreatedAt, &revokedAt, &item.OwnerTimezone)
	if errors.Is(err, sql.ErrNoRows) {
		return McpCredential{}, ErrNotFound
	}
	if err != nil {
		return McpCredential{}, fmt.Errorf("query credential: %w", err)
	}
	item.RevokedAt = nullString(revokedAt)
	filled, err := s.fillCredentialScopes(ctx, []McpCredential{item})
	if err != nil {
		return McpCredential{}, err
	}
	return filled[0], nil
}

// RevokeMcpCredential 软撤销；已撤销视为成功（幂等），完全不存在返回 ErrNotFound。
func (s *Store) RevokeMcpCredential(ctx context.Context, id string, now time.Time) error {
	result, err := s.db.ExecContext(ctx,
		"UPDATE mcp_credential SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL",
		storeTime(now), id)
	if err != nil {
		return fmt.Errorf("revoke credential: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected > 0 {
		return nil
	}
	var exists int
	err = s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM mcp_credential WHERE id = ?", id).Scan(&exists)
	if err != nil {
		return fmt.Errorf("check credential: %w", err)
	}
	if exists == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) fillCredentialScopes(ctx context.Context, items []McpCredential) ([]McpCredential, error) {
	if len(items) == 0 {
		return items, nil
	}
	modules := make(map[string][]string, len(items))
	actions := make(map[string][]string, len(items))
	for _, item := range items {
		modules[item.ID] = []string{}
		actions[item.ID] = []string{}
	}

	rows, err := s.db.QueryContext(ctx,
		"SELECT credential_id, module FROM mcp_scope ORDER BY credential_id, module")
	if err != nil {
		return nil, fmt.Errorf("list credential scopes: %w", err)
	}
	for rows.Next() {
		var credentialID, module string
		if err := rows.Scan(&credentialID, &module); err != nil {
			rows.Close()
			return nil, err
		}
		if _, ok := modules[credentialID]; ok {
			modules[credentialID] = append(modules[credentialID], module)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	rows, err = s.db.QueryContext(ctx,
		"SELECT credential_id, action FROM mcp_action ORDER BY credential_id, action")
	if err != nil {
		return nil, fmt.Errorf("list credential actions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var credentialID, action string
		if err := rows.Scan(&credentialID, &action); err != nil {
			return nil, err
		}
		if _, ok := modules[credentialID]; ok {
			actions[credentialID] = append(actions[credentialID], action)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range items {
		items[i].Modules = modules[items[i].ID]
		items[i].Actions = actions[items[i].ID]
	}
	return items, nil
}
