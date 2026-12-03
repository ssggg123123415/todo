package localdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "local.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func int64Ptr(value int64) *int64 { return &value }

func TestMetaDefaultsAndReset(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	meta, err := db.Meta(ctx)
	if err != nil {
		t.Fatalf("Meta() error = %v", err)
	}
	if meta.PullSeq != 0 || meta.Epoch != 0 || meta.LastSyncedAt != nil {
		t.Fatalf("unexpected defaults: %+v", meta)
	}

	now := time.Now().UTC()
	if err := db.SetMeta(ctx, 7, 3, &now); err != nil {
		t.Fatalf("SetMeta() error = %v", err)
	}
	meta, err = db.Meta(ctx)
	if err != nil || meta.PullSeq != 7 || meta.Epoch != 3 || meta.LastSyncedAt == nil {
		t.Fatalf("unexpected meta after SetMeta: %+v err=%v", meta, err)
	}

	if _, err := db.Enqueue(ctx, Operation{
		BatchID:           "batch-1",
		ClientOperationID: "op-1",
		EntityType:        "task",
		Action:            "create",
		EntityID:          "tmp_1",
		TempID:            "tmp_1",
		Origin:            "windows_detail",
		Payload:           json.RawMessage(`{"title":"x"}`),
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	if err := db.ResetForEpoch(ctx, 4); err != nil {
		t.Fatalf("ResetForEpoch() error = %v", err)
	}
	meta, err = db.Meta(ctx)
	if err != nil {
		t.Fatalf("Meta() error = %v", err)
	}
	if meta.PullSeq != 0 || meta.Epoch != 4 || meta.LastSyncedAt != nil {
		t.Fatalf("unexpected meta after reset: %+v", meta)
	}
	if count, err := db.PendingCount(ctx); err != nil || count != 0 {
		t.Fatalf("PendingCount() = %d, err=%v; want 0", count, err)
	}
}

func TestQueueConstraintsAndList(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	valid := []Operation{
		{
			BatchID: "batch-1", ClientOperationID: "create-task", EntityType: "task", Action: "create",
			EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_detail",
			Payload: json.RawMessage(`{"title":"买菜"}`),
		},
		{
			BatchID: "batch-1", ClientOperationID: "update-task", EntityType: "task", Action: "update",
			EntityID: "t_1", BaseVersion: int64Ptr(1), Origin: "windows_capture",
			Payload: json.RawMessage(`{"title":"买菜（已改）"}`),
		},
		{
			BatchID: "batch-1", ClientOperationID: "delete-task", EntityType: "task", Action: "delete",
			EntityID: "t_2", BaseVersion: int64Ptr(2),
		},
		{
			BatchID: "batch-2", ClientOperationID: "config", EntityType: "financeConfig", Action: "update",
			EntityID: "owner", Payload: json.RawMessage(`{"currency":"CNY"}`),
		},
		{
			BatchID: "batch-2", ClientOperationID: "module", EntityType: "moduleSetting", Action: "update",
			EntityID: "finance", Payload: json.RawMessage(`{"enabled":true}`),
		},
	}

	for _, op := range valid {
		if _, err := db.Enqueue(ctx, op); err != nil {
			t.Fatalf("Enqueue(%s) error = %v", op.ClientOperationID, err)
		}
	}

	stats, err := db.QueueStats(ctx)
	if err != nil {
		t.Fatalf("QueueStats() error = %v", err)
	}
	if stats.Total != len(valid) || stats.ByState[StatePending] != len(valid) {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	items, total, err := db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if total != len(valid) || len(items) != len(valid) {
		t.Fatalf("ListQueue() total=%d items=%d", total, len(items))
	}
	if items[0].ClientOperationID != "create-task" || items[0].TempID != "tmp_1" {
		t.Fatalf("unexpected first item: %+v", items[0])
	}
	if items[1].BaseVersion == nil || *items[1].BaseVersion != 1 {
		t.Fatalf("base version not persisted: %+v", items[1])
	}
	if items[2].Payload != nil {
		t.Fatalf("delete payload should be nil: %s", items[2].Payload)
	}
}

func TestQueueRejectsContractViolations(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	validPayload := json.RawMessage(`{"title":"x"}`)
	base := Operation{
		BatchID: "batch-1", ClientOperationID: "base", EntityType: "task", Action: "create",
		EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_detail", Payload: validPayload,
	}

	cases := []struct {
		name string
		op   Operation
	}{
		{
			name: "create missing tempId",
			op: Operation{BatchID: "b", ClientOperationID: "c1", EntityType: "task", Action: "create",
				EntityID: "tmp_1", Origin: "windows_detail", Payload: validPayload},
		},
		{
			name: "create tempId mismatch",
			op: Operation{BatchID: "b", ClientOperationID: "c2", EntityType: "task", Action: "create",
				EntityID: "tmp_1", TempID: "tmp_2", Origin: "windows_detail", Payload: validPayload},
		},
		{
			name: "delete with payload",
			op: Operation{BatchID: "b", ClientOperationID: "c3", EntityType: "task", Action: "delete",
				EntityID: "t_1", BaseVersion: int64Ptr(1), Payload: validPayload},
		},
		{
			name: "update task without baseVersion",
			op: Operation{BatchID: "b", ClientOperationID: "c4", EntityType: "task", Action: "update",
				EntityID: "t_1", Origin: "windows_detail", Payload: validPayload},
		},
		{
			name: "create task without origin",
			op: Operation{BatchID: "b", ClientOperationID: "c5", EntityType: "task", Action: "create",
				EntityID: "tmp_5", TempID: "tmp_5", Payload: validPayload},
		},
		{
			name: "budget delete",
			op: Operation{BatchID: "b", ClientOperationID: "c6", EntityType: "budget", Action: "delete",
				EntityID: "owner", BaseVersion: int64Ptr(1)},
		},
		{
			name: "module setting create",
			op: Operation{BatchID: "b", ClientOperationID: "c7", EntityType: "moduleSetting", Action: "create",
				EntityID: "finance", TempID: "finance", Payload: validPayload},
		},
		{
			name: "invalid module setting id",
			op: Operation{BatchID: "b", ClientOperationID: "c8", EntityType: "moduleSetting", Action: "update",
				EntityID: "health2", Payload: validPayload},
		},
		{
			name: "unknown entity",
			op: Operation{BatchID: "b", ClientOperationID: "c9", EntityType: "unknown", Action: "update",
				EntityID: "x", BaseVersion: int64Ptr(1), Payload: validPayload},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := db.Enqueue(ctx, testCase.op); err == nil {
				t.Fatalf("Enqueue() expected error for %s", testCase.name)
			}
		})
	}

	if _, err := db.Enqueue(ctx, base); err != nil {
		t.Fatalf("baseline Enqueue() error = %v", err)
	}
}

func TestOperationState(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	id, err := db.Enqueue(ctx, Operation{
		BatchID: "b", ClientOperationID: "op", EntityType: "task", Action: "create",
		EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_detail",
		Payload: json.RawMessage(`{"title":"x"}`),
	})
	if err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	if err := db.SetOperationState(ctx, id, StateConflict, "VERSION_CONFLICT", "conflict", []byte(`["title"]`)); err != nil {
		t.Fatalf("SetOperationState() error = %v", err)
	}
	stats, err := db.QueueStats(ctx)
	if err != nil {
		t.Fatalf("QueueStats() error = %v", err)
	}
	if stats.ByState[StateConflict] != 1 || stats.ByState[StatePending] != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	if err := db.SetOperationState(ctx, id, "applied", "", "", nil); err == nil {
		t.Fatal("SetOperationState() accepted invalid state")
	}
	if err := db.SetOperationState(ctx, 9999, StateFailed, "", "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetOperationState() missing id error = %v", err)
	}
}

func TestIdempotencyFirstWins(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	first, created, err := db.PutIdempotency(ctx, IdempotencyRecord{
		Scope: "POST /capture/commit", ClientRequestID: "req-1",
		ResponseStatus: 201, ResultJSON: `{"ok":true,"value":1}`,
	})
	if err != nil || !created {
		t.Fatalf("PutIdempotency() created=%v err=%v", created, err)
	}
	if first.ResultJSON != `{"ok":true,"value":1}` {
		t.Fatalf("unexpected first record: %+v", first)
	}

	second, created, err := db.PutIdempotency(ctx, IdempotencyRecord{
		Scope: "POST /capture/commit", ClientRequestID: "req-1",
		ResponseStatus: 200, ResultJSON: `{"ok":true,"value":2}`,
	})
	if err != nil || created {
		t.Fatalf("PutIdempotency() second created=%v err=%v", created, err)
	}
	if second.ResponseStatus != 201 || second.ResultJSON != first.ResultJSON {
		t.Fatalf("idempotency result was overwritten: %+v", second)
	}

	if _, err := db.GetIdempotency(ctx, "POST /capture/commit", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetIdempotency() missing error = %v", err)
	}
}

func TestRetryFailedResetsRows(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	id, err := db.Enqueue(ctx, Operation{
		BatchID: "b", ClientOperationID: "op", EntityType: "task", Action: "create",
		EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_capture",
		Payload: json.RawMessage(`{"title":"x"}`),
	})
	if err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := db.SetOperationState(ctx, id, StateFailed, "REJECTED", "bad", nil); err != nil {
		t.Fatalf("SetOperationState() error = %v", err)
	}

	retried, err := db.RetryFailed(ctx)
	if err != nil || retried != 1 {
		t.Fatalf("RetryFailed() = %d, err=%v", retried, err)
	}
	items, _, err := db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if items[0].State != StatePending || items[0].ErrorCode != "" || items[0].ErrorMessage != "" {
		t.Fatalf("failed row not reset: %+v", items[0])
	}
}

// TestRetryFailedResetsModuleDisabled 覆盖 AC-FR09-07：停用导致失败的队列项可在重新启用后重试。
func TestRetryFailedResetsModuleDisabled(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	id, err := db.Enqueue(ctx, Operation{
		BatchID: "b", ClientOperationID: "module-disabled", EntityType: "task", Action: "create",
		EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_capture",
		Payload: json.RawMessage(`{"title":"x"}`),
	})
	if err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
	if err := db.SetOperationState(ctx, id, StateFailed, "MODULE_DISABLED", "模块已停用", nil); err != nil {
		t.Fatalf("SetOperationState() error = %v", err)
	}

	retried, err := db.RetryFailed(ctx)
	if err != nil || retried != 1 {
		t.Fatalf("RetryFailed() = %d, err=%v", retried, err)
	}
	items, _, err := db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if items[0].State != StatePending || items[0].ErrorCode != "" {
		t.Fatalf("MODULE_DISABLED row not reset: %+v", items[0])
	}
}

func TestMigrateSyncingStateToSubmitting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.db")
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	legacy := `
CREATE TABLE sync_queue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id TEXT,
    client_operation_id TEXT NOT NULL UNIQUE,
    entity_type TEXT NOT NULL,
    op TEXT NOT NULL,
    entity_id TEXT NOT NULL DEFAULT '',
    temp_id TEXT,
    base_version INTEGER,
    origin TEXT,
    payload TEXT,
    state TEXT NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','syncing','conflict','failed')),
    error_code TEXT,
    error_message TEXT,
    conflict_fields TEXT,
    attempt_count INTEGER NOT NULL DEFAULT 0,
    next_retry_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
INSERT INTO sync_queue (batch_id, client_operation_id, entity_type, op, entity_id, temp_id, origin, payload, state, attempt_count, created_at, updated_at)
VALUES ('b', 'op', 'task', 'create', 'tmp_1', 'tmp_1', 'windows_capture', '{"title":"x"}', 'syncing', 1, '2026-11-28T00:00:00Z', '2026-11-28T00:00:00Z');`
	if _, err := raw.Exec(legacy); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() legacy db error = %v", err)
	}
	defer db.Close()

	items, _, err := db.ListQueue(context.Background(), 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if len(items) != 1 || items[0].State != StateSubmitting || items[0].Attempts != 1 {
		t.Fatalf("legacy syncing row not migrated: %+v", items)
	}
}

func TestMigrateLegacyColumnNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "local.db")
	raw, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	legacy := `
CREATE TABLE sync_queue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id TEXT NOT NULL,
    client_operation_id TEXT NOT NULL UNIQUE,
    entity_type TEXT NOT NULL,
    action TEXT NOT NULL,
    entity_id TEXT NOT NULL DEFAULT '',
    temp_id TEXT NOT NULL DEFAULT '',
    base_version INTEGER,
    origin TEXT,
    payload TEXT,
    state TEXT NOT NULL DEFAULT 'pending',
    error_code TEXT,
    error_message TEXT,
    conflict_fields TEXT,
    attempts INTEGER NOT NULL DEFAULT 0,
    next_retry_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE local_idempotency (
    scope TEXT NOT NULL,
    client_request_id TEXT NOT NULL,
    response_status INTEGER NOT NULL,
    response_body TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (scope, client_request_id)
);`
	if _, err := raw.Exec(legacy); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	_ = raw.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open() legacy db error = %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	if _, err := db.Enqueue(ctx, Operation{
		BatchID: "b", ClientOperationID: "op", EntityType: "task", Action: "create",
		EntityID: "tmp_1", TempID: "tmp_1", Origin: "windows_capture",
		Payload: json.RawMessage(`{"title":"x"}`),
	}); err != nil {
		t.Fatalf("Enqueue() after migration error = %v", err)
	}
	if _, _, err := db.PutIdempotency(ctx, IdempotencyRecord{
		Scope: "s", ClientRequestID: "r", ResponseStatus: 200, ResultJSON: `{"ok":true}`,
	}); err != nil {
		t.Fatalf("PutIdempotency() after migration error = %v", err)
	}
}

func TestApplyPullChangeModuleSetting(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)

	if err := db.ApplyPullChange(ctx, PullChange{
		EntityType: "moduleSetting",
		EntityID:   "tasks",
		Op:         "upsert",
		Entity:     json.RawMessage(`{"module":"tasks","enabled":false,"updatedAt":"2026-12-01T00:00:00Z"}`),
	}, time.UTC); err != nil {
		t.Fatalf("ApplyPullChange(upsert) error = %v", err)
	}
	enabled, known, err := db.ModuleEnabled(ctx, "tasks")
	if err != nil || !known || enabled {
		t.Fatalf("ModuleEnabled() = %v, %v, %v; want false, true, nil", enabled, known, err)
	}

	// enabled=null 表示服务端没有可用状态，清除本地行。
	if err := db.ApplyPullChange(ctx, PullChange{
		EntityType: "moduleSetting",
		EntityID:   "tasks",
		Op:         "upsert",
		Entity:     json.RawMessage(`{"module":"tasks","enabled":null}`),
	}, time.UTC); err != nil {
		t.Fatalf("ApplyPullChange(null) error = %v", err)
	}
	if _, known, err := db.ModuleEnabled(ctx, "tasks"); err != nil || known {
		t.Fatalf("ModuleEnabled() after null = known:%v err:%v; want known=false", known, err)
	}
}
