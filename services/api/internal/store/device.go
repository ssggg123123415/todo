package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrDeviceAlreadyBound   = errors.New("device already bound")
	ErrDeviceNotBound       = errors.New("device not bound")
	ErrUnbindAlreadyPending = errors.New("unbind already pending")
	ErrUnbindNotPending     = errors.New("unbind not pending")
	ErrLocalDataPending     = errors.New("local data pending")
)

// Device 对应 openapi.yaml 的 Device；不包含设备密钥摘要。
type Device struct {
	ID                string  `json:"id"`
	DisplayName       string  `json:"displayName"`
	Platform          string  `json:"platform"`
	Status            string  `json:"status"`
	BoundAt           string  `json:"boundAt"`
	UnbindRequestedAt *string `json:"unbindRequestedAt"`
}

const deviceColumns = `id, display_name, platform, status, bound_at, unbind_requested_at`

func scanDevice(row rowScanner) (Device, error) {
	var item Device
	var requested sql.NullString
	if err := row.Scan(&item.ID, &item.DisplayName, &item.Platform, &item.Status, &item.BoundAt, &requested); err != nil {
		return Device{}, err
	}
	item.UnbindRequestedAt = nullString(requested)
	return item, nil
}

// GetDevice 返回当前占用唯一激活槽的设备（active 或 pending_unbind），无绑定返回 nil。
func (s *Store) GetDevice(ctx context.Context) (*Device, error) {
	item, err := scanDevice(s.db.QueryRowContext(ctx,
		"SELECT "+deviceColumns+" FROM device_binding WHERE active_slot = 1"))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get device: %w", err)
	}
	return &item, nil
}

func (s *Store) GetDeviceByID(ctx context.Context, id string) (Device, error) {
	item, err := scanDevice(s.db.QueryRowContext(ctx,
		"SELECT "+deviceColumns+" FROM device_binding WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrNotFound
	}
	if err != nil {
		return Device{}, fmt.Errorf("get device by id: %w", err)
	}
	return item, nil
}

// BindDevice 占用唯一激活槽并将会话关联到设备。
// 槽位被同一 device_key_hash 占用时视为同一设备重新绑定：复用原绑定行并把当前会话关联过去，
// 不新建、不改动绑定状态与解绑流程；被另一把设备密钥占用时返回 ErrDeviceAlreadyBound。
func (s *Store) BindDevice(ctx context.Context, sessionID, deviceKeyHash, displayName string, now time.Time) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, fmt.Errorf("begin bind device: %w", err)
	}
	defer tx.Rollback()

	timestamp := storeTime(now)
	var id string
	var occupyingHash string
	err = tx.QueryRowContext(ctx,
		"SELECT id, device_key_hash FROM device_binding WHERE active_slot = 1").
		Scan(&id, &occupyingHash)
	switch {
	case err == nil:
		// 槽位已被占用：只有同一设备密钥可幂等重绑（GAP-03），单设备约束不放宽。
		if occupyingHash != deviceKeyHash {
			return Device{}, ErrDeviceAlreadyBound
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE device_binding SET display_name = ? WHERE id = ?", displayName, id); err != nil {
			return Device{}, fmt.Errorf("refresh device binding: %w", err)
		}
	case errors.Is(err, sql.ErrNoRows):
		// 已解绑的历史绑定（密码重置或显式解绑）允许同一设备密钥重新占用激活槽：
		// 复用原绑定行，保留设备历史并避开 device_key_hash 的唯一约束。
		// 不同设备密钥在槽位空闲时仍会新建绑定，不会自动顶掉当前激活设备。
		err = tx.QueryRowContext(ctx,
			"SELECT id FROM device_binding WHERE device_key_hash = ? AND status = 'unbound'",
			deviceKeyHash).Scan(&id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			id, err = newID()
			if err != nil {
				return Device{}, err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO device_binding (id, device_key_hash, display_name, platform, status, active_slot, bound_at)
				 VALUES (?, ?, ?, 'windows', 'active', 1, ?)`,
				id, deviceKeyHash, displayName, timestamp); err != nil {
				if strings.Contains(err.Error(), "UNIQUE constraint failed") {
					return Device{}, ErrDeviceAlreadyBound
				}
				return Device{}, fmt.Errorf("insert device: %w", err)
			}
		case err != nil:
			return Device{}, fmt.Errorf("look up device binding: %w", err)
		default:
			if _, err := tx.ExecContext(ctx,
				`UPDATE device_binding
				 SET display_name = ?, platform = 'windows', status = 'active', active_slot = 1,
				     bound_at = ?, unbind_requested_at = NULL, unbound_at = NULL, release_reason = NULL
				 WHERE id = ?`, displayName, timestamp, id); err != nil {
				if strings.Contains(err.Error(), "UNIQUE constraint failed") {
					return Device{}, ErrDeviceAlreadyBound
				}
				return Device{}, fmt.Errorf("reactivate device: %w", err)
			}
		}
	default:
		return Device{}, fmt.Errorf("look up active device: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE session SET device_id = ? WHERE id = ?", id, sessionID); err != nil {
		return Device{}, fmt.Errorf("bind session to device: %w", err)
	}
	item, err := scanDevice(tx.QueryRowContext(ctx,
		"SELECT "+deviceColumns+" FROM device_binding WHERE id = ?", id))
	if err != nil {
		return Device{}, fmt.Errorf("reload device: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Device{}, fmt.Errorf("commit bind device: %w", err)
	}
	return item, nil
}

func (s *Store) RequestUnbind(ctx context.Context, now time.Time) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Device{}, fmt.Errorf("begin request unbind: %w", err)
	}
	defer tx.Rollback()

	current, err := activeDeviceTx(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, ErrDeviceNotBound
	}
	if err != nil {
		return Device{}, err
	}
	if current.Status == "pending_unbind" {
		return Device{}, ErrUnbindAlreadyPending
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE device_binding SET status = 'pending_unbind', unbind_requested_at = ? WHERE id = ?`,
		timestamp, current.ID); err != nil {
		return Device{}, fmt.Errorf("mark pending unbind: %w", err)
	}
	item, err := scanDevice(tx.QueryRowContext(ctx,
		"SELECT "+deviceColumns+" FROM device_binding WHERE id = ?", current.ID))
	if err != nil {
		return Device{}, fmt.Errorf("reload device: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Device{}, fmt.Errorf("commit request unbind: %w", err)
	}
	return item, nil
}

func (s *Store) CancelUnbind(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cancel unbind: %w", err)
	}
	defer tx.Rollback()

	current, err := activeDeviceTx(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnbindNotPending
	}
	if err != nil {
		return err
	}
	if current.Status != "pending_unbind" {
		return ErrUnbindNotPending
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE device_binding SET status = 'active', unbind_requested_at = NULL WHERE id = ?`,
		current.ID); err != nil {
		return fmt.Errorf("cancel unbind: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cancel unbind: %w", err)
	}
	return nil
}

// ConfirmUnbind 完成解绑：占用槽释放、记录原因 user、吊销该设备全部会话。
func (s *Store) ConfirmUnbind(ctx context.Context, localQueueEmpty, draftEmpty bool, now time.Time) (int64, error) {
	if !localQueueEmpty || !draftEmpty {
		return 0, ErrLocalDataPending
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin confirm unbind: %w", err)
	}
	defer tx.Rollback()

	current, err := activeDeviceTx(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrUnbindNotPending
	}
	if err != nil {
		return 0, err
	}
	if current.Status != "pending_unbind" {
		return 0, ErrUnbindNotPending
	}
	revoked, err := finalizeUnbindTx(ctx, tx, current.ID, "user", now)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit confirm unbind: %w", err)
	}
	return revoked, nil
}

// ForceUnbind 由本机管理员执行：无绑定视为成功（0 吊销）。
func (s *Store) ForceUnbind(ctx context.Context, now time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin force unbind: %w", err)
	}
	defer tx.Rollback()

	current, err := activeDeviceTx(ctx, tx)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	revoked, err := finalizeUnbindTx(ctx, tx, current.ID, "admin_force", now)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit force unbind: %w", err)
	}
	return revoked, nil
}

func activeDeviceTx(ctx context.Context, tx *sql.Tx) (Device, error) {
	return scanDevice(tx.QueryRowContext(ctx,
		"SELECT "+deviceColumns+" FROM device_binding WHERE active_slot = 1"))
}

func finalizeUnbindTx(ctx context.Context, tx *sql.Tx, deviceID, reason string, now time.Time) (int64, error) {
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE device_binding
		 SET status = 'unbound', active_slot = NULL, unbound_at = ?, release_reason = ?
		 WHERE id = ?`, timestamp, reason, deviceID); err != nil {
		return 0, fmt.Errorf("finalize device unbind: %w", err)
	}
	result, err := tx.ExecContext(ctx,
		`UPDATE session SET revoked_at = ?, revoke_reason = 'device_unbind'
		 WHERE device_id = ? AND revoked_at IS NULL`, timestamp, deviceID)
	if err != nil {
		return 0, fmt.Errorf("revoke device sessions: %w", err)
	}
	revoked, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count revoked sessions: %w", err)
	}
	return revoked, nil
}
