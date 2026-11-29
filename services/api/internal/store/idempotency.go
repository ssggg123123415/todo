package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

type StoredResponse struct {
	Status int
	Body   []byte
}

// ClaimIdempotency 尝试占用幂等键。返回 claimed=true 表示由当前请求执行；
// 返回 claimed=false 时 existing 是首次请求的响应。并发同键会短暂轮询等待首次结果。
func (s *Store) ClaimIdempotency(ctx context.Context, scope, key string, now time.Time) (bool, StoredResponse, error) {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO idempotency_record (scope, client_request_id, response_status, response_body, created_at)
		 VALUES (?, ?, 0, '', ?)`, scope, key, storeTime(now))
	if err == nil {
		return true, StoredResponse{}, nil
	}
	if !isUniqueConstraint(err) {
		return false, StoredResponse{}, fmt.Errorf("claim idempotency key: %w", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		var status int
		var body string
		queryErr := s.db.QueryRowContext(ctx,
			`SELECT response_status, response_body FROM idempotency_record
			 WHERE scope = ? AND client_request_id = ?`, scope, key).Scan(&status, &body)
		if queryErr == nil && status != 0 {
			return false, StoredResponse{Status: status, Body: []byte(body)}, nil
		}
		if queryErr != nil && !errors.Is(queryErr, sql.ErrNoRows) {
			return false, StoredResponse{}, fmt.Errorf("read idempotency record: %w", queryErr)
		}
		if time.Now().After(deadline) {
			return false, StoredResponse{}, ErrIdempotencyFlight
		}
		select {
		case <-ctx.Done():
			return false, StoredResponse{}, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (s *Store) FinishIdempotency(ctx context.Context, scope, key string, status int, body []byte) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE idempotency_record SET response_status = ?, response_body = ?
		 WHERE scope = ? AND client_request_id = ? AND response_status = 0`,
		status, string(body), scope, key); err != nil {
		return fmt.Errorf("finish idempotency record: %w", err)
	}
	return nil
}

func (s *Store) AbortIdempotency(ctx context.Context, scope, key string) error {
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM idempotency_record
		 WHERE scope = ? AND client_request_id = ? AND response_status = 0`,
		scope, key); err != nil {
		return fmt.Errorf("abort idempotency record: %w", err)
	}
	return nil
}

func isUniqueConstraint(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}
