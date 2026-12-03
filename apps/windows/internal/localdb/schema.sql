-- 本地 SQLite 结构（客户端私有，不参与服务端 D-2）。
-- 队列与幂等语义依据 D-4-同步契约；此文件只定义客户端本地存储，不改变契约。

PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS schema_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
INSERT OR IGNORE INTO schema_meta (key, value) VALUES ('version', '1');

-- 离线操作队列。六态由客户端维护；队列行只保存 pending/submitting/conflict/failed 四种可持久状态。
CREATE TABLE IF NOT EXISTS sync_queue (
    id                  INTEGER PRIMARY KEY AUTOINCREMENT,
    batch_id            TEXT,
    client_operation_id TEXT NOT NULL UNIQUE,
    entity_type         TEXT NOT NULL CHECK (entity_type IN (
                            'workspace','project','task','ledgerEntry','budget','financeConfig',
                            'mealRecord','workoutRecord','weightRecord','healthGoal','moduleSetting')),
    op                  TEXT NOT NULL CHECK (op IN ('create','update','delete')),
    entity_id           TEXT NOT NULL DEFAULT '',
    temp_id             TEXT,
    base_version        INTEGER CHECK (base_version IS NULL OR base_version >= 1),
    origin              TEXT CHECK (origin IS NULL OR origin IN ('windows_capture','windows_detail')),
    payload             TEXT,
    state               TEXT NOT NULL DEFAULT 'pending'
                            CHECK (state IN ('pending','submitting','conflict','failed')),
    error_code          TEXT,
    error_message       TEXT,
    conflict_fields     TEXT,
    attempt_count       INTEGER NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_retry_at       TEXT,
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL,

    -- D-4 §3：create 的 entityId 必须等于 tempId
    CHECK (op <> 'create' OR (temp_id <> '' AND entity_id = temp_id)),
    -- update/delete 必须指向正式 id 或同批前序临时 id
    CHECK (op = 'create' OR entity_id <> ''),
    -- payload 为全量替换；delete 禁止携带
    CHECK (
        (op = 'delete' AND payload IS NULL)
        OR (op IN ('create','update') AND payload IS NOT NULL)
    ),
    -- 版本化实体 update/delete 必带 baseVersion；配置类不带
    CHECK (
        op = 'create'
        OR entity_type IN ('financeConfig','healthGoal','moduleSetting')
        OR base_version IS NOT NULL
    ),
    -- 配置类只允许 update；预算禁止 delete
    CHECK (entity_type NOT IN ('financeConfig','healthGoal','moduleSetting') OR op = 'update'),
    CHECK (NOT (entity_type = 'budget' AND op = 'delete')),
    -- origin 仅五类业务记录的 create/update 必填
    CHECK (
        entity_type NOT IN ('task','ledgerEntry','mealRecord','workoutRecord','weightRecord')
        OR op = 'delete'
        OR origin IS NOT NULL
    ),
    CHECK (
        origin IS NULL
        OR (entity_type IN ('task','ledgerEntry','mealRecord','workoutRecord','weightRecord')
            AND op IN ('create','update'))
    ),
    -- 单例实体标识（D-4 §3）
    CHECK (entity_type <> 'moduleSetting' OR entity_id IN ('tasks','finance','health')),
    CHECK (entity_type NOT IN ('financeConfig','healthGoal','budget') OR entity_id = 'owner')
);
CREATE INDEX IF NOT EXISTS ix_sync_queue_state ON sync_queue(state, id);
CREATE INDEX IF NOT EXISTS ix_sync_queue_batch ON sync_queue(batch_id, id);
CREATE INDEX IF NOT EXISTS ix_sync_queue_entity ON sync_queue(entity_type, entity_id);

-- 非 sync 写接口的本地幂等记录（D-4 §3.2），永久保留、不清理。
CREATE TABLE IF NOT EXISTS local_idempotency (
    scope             TEXT NOT NULL,
    client_request_id TEXT NOT NULL,
    response_status   INTEGER NOT NULL CHECK (response_status BETWEEN 100 AND 599),
    result_json       TEXT NOT NULL,
    created_at        TEXT NOT NULL,
    PRIMARY KEY (scope, client_request_id)
);
CREATE INDEX IF NOT EXISTS ix_local_idempotency_created ON local_idempotency(created_at);

-- 同步游标与纪元（D-4 §2、§2.1）。pullSeq 只能由客户端自己的拉取推进。
CREATE TABLE IF NOT EXISTS sync_meta (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    pull_seq       INTEGER NOT NULL DEFAULT 0 CHECK (pull_seq >= 0),
    sync_epoch     INTEGER NOT NULL DEFAULT 0 CHECK (sync_epoch >= 0),
    last_synced_at TEXT
);
INSERT OR IGNORE INTO sync_meta (id, pull_seq, sync_epoch, last_synced_at) VALUES (1, 0, 0, NULL);

-- 本地任务投影：/sync 就绪前承载捕获进来的任务，供任务页与提醒撤销使用。
CREATE TABLE IF NOT EXISTS local_tasks (
    task_id      TEXT PRIMARY KEY,
    title        TEXT NOT NULL,
    due_date     TEXT,
    due_time     TEXT,
    priority         TEXT NOT NULL DEFAULT 'none',
    project_name     TEXT,
    project_id       TEXT,
    notes            TEXT,
    recurrence_rule  TEXT NOT NULL DEFAULT 'none',
    recurrence_until TEXT,
    series_id        TEXT,
    completed_at     TEXT,
    status           TEXT NOT NULL DEFAULT 'active'
                         CHECK (status IN ('active','completed','deleted')),
    version          INTEGER,
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_local_tasks_status ON local_tasks(status, due_date, due_time);

-- 提醒调度用的本地任务投影（提醒状态只存本地，D-1 不入服务端模型）。
CREATE TABLE IF NOT EXISTS reminder_tasks (
    task_id    TEXT PRIMARY KEY,
    title      TEXT NOT NULL,
    due_at     TEXT NOT NULL,
    occurrence TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'active'
                   CHECK (status IN ('active','completed','deleted')),
    updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_reminder_tasks_due ON reminder_tasks(status, due_at);

-- 提醒去重记录，主键即 (taskId, dueAt, occurrence)；弹窗出现后持久化。
-- skipped 表示模块停用期间到期、按 AC-FR09-16 不补弹的项。
CREATE TABLE IF NOT EXISTS reminder_fired (
    task_id    TEXT NOT NULL,
    due_at     TEXT NOT NULL,
    occurrence TEXT NOT NULL DEFAULT '',
    fired_at   TEXT NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('due','missed','skipped')),
    PRIMARY KEY (task_id, due_at, occurrence)
);
CREATE INDEX IF NOT EXISTS ix_reminder_fired_at ON reminder_fired(fired_at);

-- 模块开关的本地投影（客户端扩展，不属于 D-4 三个同步表，不进 /sync）。
-- 离线期间以最近一次同步/拉取的状态判断模块是否可用（PRD FR-08、AC-FR09-04/16）。
CREATE TABLE IF NOT EXISTS local_modules (
    module     TEXT PRIMARY KEY CHECK (module IN ('tasks','finance','health')),
    enabled    INTEGER NOT NULL CHECK (enabled IN (0,1)),
    updated_at TEXT NOT NULL
);
