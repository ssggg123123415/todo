package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrAlreadyInitialized = errors.New("owner already initialized")
)

type Store struct {
	db *sql.DB
}

func New(database *sql.DB) *Store {
	return &Store{db: database}
}

type Owner struct {
	Timezone     string
	PasswordHash string
	PasswordAlgo string
}

func (s *Store) Owner(ctx context.Context) (Owner, error) {
	var owner Owner
	err := s.db.QueryRowContext(ctx,
		"SELECT timezone, password_hash, password_algo FROM owner WHERE id = 'owner'").
		Scan(&owner.Timezone, &owner.PasswordHash, &owner.PasswordAlgo)
	if errors.Is(err, sql.ErrNoRows) {
		return Owner{}, ErrNotFound
	}
	if err != nil {
		return Owner{}, fmt.Errorf("query owner: %w", err)
	}
	return owner, nil
}

// Initialize 在一个事务内创建所有者与首个会话，重复调用返回 ErrAlreadyInitialized。
func (s *Store) Initialize(ctx context.Context, passwordHash, passwordAlgo, timezone, sessionID, tokenHash string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin initialize transaction: %w", err)
	}
	defer tx.Rollback()

	var ownerCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM owner").Scan(&ownerCount); err != nil {
		return fmt.Errorf("count owner: %w", err)
	}
	if ownerCount > 0 {
		return ErrAlreadyInitialized
	}

	timestamp := formatTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO owner (id, password_hash, password_algo, timezone, initialized_at, updated_at)
		 VALUES ('owner', ?, ?, ?, ?, ?)`,
		passwordHash, passwordAlgo, timezone, timestamp, timestamp); err != nil {
		return fmt.Errorf("insert owner: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO session (id, token_hash, device_id, created_at, last_seen_at, revoked_at, revoke_reason)
		 VALUES (?, ?, NULL, ?, ?, NULL, NULL)`,
		sessionID, tokenHash, timestamp, timestamp); err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	// 默认“个人”工作区；收件箱是 project_id 为空的虚拟视图，不建实体行。
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return err
	}
	workspaceID, err := newID()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workspace (id, name, version, deleted_at, created_at, updated_at, change_seq)
		 VALUES (?, '个人', 1, NULL, ?, ?, ?)`,
		workspaceID, timestamp, timestamp, seq); err != nil {
		return fmt.Errorf("insert default workspace: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit initialize transaction: %w", err)
	}
	return nil
}

type Session struct {
	ID            string
	CreatedAt     string
	OwnerTimezone string
	DeviceID      *string
}

// SessionByTokenHash 只返回未撤销的会话。
func (s *Store) SessionByTokenHash(ctx context.Context, tokenHash string) (Session, error) {
	var session Session
	var deviceID sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT s.id, s.created_at, o.timezone, s.device_id
		 FROM session s JOIN owner o ON o.id = 'owner'
		 WHERE s.token_hash = ? AND s.revoked_at IS NULL`, tokenHash).
		Scan(&session.ID, &session.CreatedAt, &session.OwnerTimezone, &deviceID)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("query session: %w", err)
	}
	session.DeviceID = nullString(deviceID)
	return session, nil
}

func (s *Store) CreateSession(ctx context.Context, id, tokenHash string, now time.Time) error {
	timestamp := formatTime(now)
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO session (id, token_hash, device_id, created_at, last_seen_at, revoked_at, revoke_reason)
		 VALUES (?, ?, NULL, ?, ?, NULL, NULL)`,
		id, tokenHash, timestamp, timestamp); err != nil {
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

func (s *Store) TouchSession(ctx context.Context, id string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		"UPDATE session SET last_seen_at = ? WHERE id = ?", formatTime(now), id); err != nil {
		return fmt.Errorf("touch session: %w", err)
	}
	return nil
}

func (s *Store) RevokeSession(ctx context.Context, id, reason string, now time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		"UPDATE session SET revoked_at = ?, revoke_reason = ? WHERE id = ? AND revoked_at IS NULL",
		formatTime(now), reason, id); err != nil {
		return fmt.Errorf("revoke session: %w", err)
	}
	return nil
}

// ResetPassword 由本机管理员执行：在一个事务内更新密码，吊销全部会话与 MCP 凭据，
// 并把当前激活的设备绑定以 unbound 收尾、释放唯一激活槽，使原设备可用同一设备密钥
// 重新登录后绑定；不删除任何业务数据。返回本次被吊销的会话数。
func (s *Store) ResetPassword(ctx context.Context, passwordHash, passwordAlgo string, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin reset password: %w", err)
	}
	defer tx.Rollback()

	timestamp := formatTime(now)
	result, err := tx.ExecContext(ctx,
		"UPDATE owner SET password_hash = ?, password_algo = ?, updated_at = ? WHERE id = 'owner'",
		passwordHash, passwordAlgo, timestamp)
	if err != nil {
		return 0, fmt.Errorf("update owner password: %w", err)
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return 0, ErrNotFound
	}

	// 保留绑定历史并释放唯一激活槽：与强制解绑一致，以 unbound 收尾。
	// release_reason 沿用 schema 既有的 admin_force（重置密码由本机管理员执行，
	// 冻结 schema 未定义独立枚举，不为此新建迁移）。
	if _, err := tx.ExecContext(ctx,
		`UPDATE device_binding
		 SET status = 'unbound', active_slot = NULL, unbound_at = ?, release_reason = 'admin_force'
		 WHERE active_slot = 1`, timestamp); err != nil {
		return 0, fmt.Errorf("release device binding: %w", err)
	}

	revoked, err := tx.ExecContext(ctx,
		"UPDATE session SET revoked_at = ?, revoke_reason = 'password_reset' WHERE revoked_at IS NULL",
		timestamp)
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	count, err := revoked.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count revoked sessions: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		"UPDATE mcp_credential SET revoked_at = ? WHERE revoked_at IS NULL",
		timestamp); err != nil {
		return 0, fmt.Errorf("revoke mcp credentials: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit reset password: %w", err)
	}
	return count, nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
