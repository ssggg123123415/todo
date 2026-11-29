-- =============================================================
-- D-2 建表脚本（v1.1，2026-11-28 变更单 CR-004）  SQLite
-- 依据：PRD v1.4；PRD评审答复（1A~4A 与技术口径）；D-1 实体图 v1.1
-- 状态：CR-004 新增 recurrence_anchor_day 与重复必填约束；需 QA 重建库并重跑 up/down；冻结后改动走变更单，经监工签署，版本 +0.1
-- 约定：
--   1) 标识符用 TEXT（UUID），便于离线临时 id 映射
--   2) 时间统一存 UTC ISO-8601 文本（2026-11-28T10:00:00Z），展示按 owner 时区
--   3) 金额存整数分；体重存 0.1kg 整数；时长存分钟
--   4) 长度按 Unicode 码点用 length(trim(x)) 校验（SQLite length 按字符计）
--   5) 参与增量同步的表都带 updated_at + change_seq；工作区、项目、任务、收支、预算、饮食、训练、体重另带 version + deleted_at
--   6) 变更序号由 sync_counter 单行分配，拉取时各表按 change_seq 归并
-- =============================================================

PRAGMA foreign_keys = ON;

-- ---------- 所有者与访问 ----------

CREATE TABLE owner (
    id                TEXT PRIMARY KEY CHECK (id = 'owner'),
    password_hash     TEXT NOT NULL,
    password_algo     TEXT NOT NULL DEFAULT 'argon2id',
    timezone          TEXT NOT NULL,              -- IANA，如 Asia/Shanghai
    initialized_at    TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);

CREATE TABLE device_binding (
    id                  TEXT PRIMARY KEY,
    device_key_hash     TEXT NOT NULL UNIQUE,
    display_name        TEXT NOT NULL,
    platform            TEXT NOT NULL DEFAULT 'windows',
    status              TEXT NOT NULL CHECK (status IN ('active','pending_unbind','unbound')),
    active_slot         INTEGER CHECK (active_slot IS NULL OR active_slot = 1),
    bound_at            TEXT NOT NULL,
    unbind_requested_at TEXT,
    unbound_at          TEXT,
    release_reason      TEXT CHECK (release_reason IS NULL OR release_reason IN ('user','admin_force')),
    CHECK (
        (status IN ('active','pending_unbind') AND active_slot = 1 AND unbound_at IS NULL)
        OR (status = 'unbound' AND active_slot IS NULL AND unbound_at IS NOT NULL)
    )
);
-- 同时只允许一台设备处于 active 或 pending_unbind
CREATE UNIQUE INDEX ux_device_single_active ON device_binding(active_slot) WHERE active_slot IS NOT NULL;

CREATE TABLE session (
    id            TEXT PRIMARY KEY,
    token_hash    TEXT NOT NULL UNIQUE,
    device_id     TEXT REFERENCES device_binding(id),
    created_at    TEXT NOT NULL,
    last_seen_at  TEXT NOT NULL,
    revoked_at    TEXT,
    revoke_reason TEXT CHECK (revoke_reason IS NULL OR revoke_reason IN ('logout','password_reset','device_unbind','admin'))
);
CREATE INDEX ix_session_device ON session(device_id);

-- ---------- MCP 凭据 ----------

CREATE TABLE mcp_credential (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 50),
    token_hash  TEXT NOT NULL UNIQUE,
    created_at  TEXT NOT NULL,
    revoked_at  TEXT
);
-- 未撤销凭据名称唯一，撤销后可复用
CREATE UNIQUE INDEX ux_mcp_credential_name ON mcp_credential(trim(name) COLLATE NOCASE) WHERE revoked_at IS NULL;

CREATE TABLE mcp_scope (
    credential_id TEXT NOT NULL REFERENCES mcp_credential(id),
    module        TEXT NOT NULL CHECK (module IN ('tasks','finance','health')),
    PRIMARY KEY (credential_id, module)
);

CREATE TABLE mcp_action (
    credential_id TEXT NOT NULL REFERENCES mcp_credential(id),
    action        TEXT NOT NULL CHECK (action IN ('read','create','update')),
    PRIMARY KEY (credential_id, action)
);

-- ---------- 任务域 ----------

CREATE TABLE workspace (
    id          TEXT PRIMARY KEY,
    name        TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 50),
    version     INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at  TEXT,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL,
    change_seq  INTEGER NOT NULL
);
CREATE UNIQUE INDEX ux_workspace_name ON workspace(trim(name) COLLATE NOCASE) WHERE deleted_at IS NULL;
CREATE INDEX ix_workspace_change ON workspace(change_seq);

CREATE TABLE project (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspace(id),
    name         TEXT NOT NULL CHECK (length(trim(name)) BETWEEN 1 AND 50),
    version      INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at   TEXT,
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    change_seq   INTEGER NOT NULL
);
CREATE UNIQUE INDEX ux_project_name ON project(workspace_id, trim(name) COLLATE NOCASE) WHERE deleted_at IS NULL;
CREATE INDEX ix_project_workspace ON project(workspace_id, deleted_at);
CREATE INDEX ix_project_change ON project(change_seq);

CREATE TABLE task (
    id                      TEXT PRIMARY KEY,
    project_id              TEXT REFERENCES project(id),   -- NULL = 收件箱
    series_id               TEXT,                          -- 重复序列，非重复为空
    occurrence_date         TEXT,                          -- 计划日期 YYYY-MM-DD
    title                   TEXT NOT NULL CHECK (length(trim(title)) BETWEEN 1 AND 200),
    due_date                TEXT,
    due_time                TEXT,                          -- HH:MM
    priority                TEXT NOT NULL DEFAULT 'none' CHECK (priority IN ('none','low','medium','high')),
    notes                   TEXT CHECK (notes IS NULL OR length(notes) <= 10000),
    status                  TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','completed')),
    completed_at            TEXT,
    recurrence_rule         TEXT NOT NULL DEFAULT 'none' CHECK (recurrence_rule IN ('none','daily','weekly','monthly')),
    recurrence_until        TEXT,
    recurrence_anchor_day   INTEGER CHECK (recurrence_anchor_day IS NULL OR recurrence_anchor_day BETWEEN 1 AND 31),
    version                 INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at              TEXT,
    source                  TEXT NOT NULL CHECK (source IN ('web','windows_capture','windows_detail','mcp')),
    created_source          TEXT NOT NULL CHECK (created_source IN ('web','windows_capture','windows_detail','mcp')),
    credential_id           TEXT REFERENCES mcp_credential(id),
    credential_name_snapshot TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    change_seq              INTEGER NOT NULL,
    CHECK (due_time IS NULL OR due_date IS NOT NULL),
    CHECK (series_id IS NULL OR occurrence_date IS NOT NULL),
    CHECK ((recurrence_rule = 'none') = (recurrence_anchor_day IS NULL)),
    CHECK (recurrence_rule = 'none' OR (due_date IS NOT NULL AND series_id IS NOT NULL AND occurrence_date IS NOT NULL)),
    CHECK ((source = 'mcp') = (credential_id IS NOT NULL))
);
-- 同序列同计划日期只生成一个未删除实例
CREATE UNIQUE INDEX ux_task_series_occurrence ON task(series_id, occurrence_date)
    WHERE series_id IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX ix_task_today ON task(status, due_date) WHERE deleted_at IS NULL;
CREATE INDEX ix_task_project ON task(project_id, status, deleted_at);
CREATE INDEX ix_task_series ON task(series_id);
CREATE INDEX ix_task_change ON task(change_seq);

-- ---------- 财务 ----------

CREATE TABLE ledger_entry (
    id                      TEXT PRIMARY KEY,
    type                    TEXT NOT NULL CHECK (type IN ('income','expense')),
    amount_cents            INTEGER NOT NULL CHECK (amount_cents BETWEEN 1 AND 99999999999),
    content                 TEXT NOT NULL CHECK (length(trim(content)) BETWEEN 1 AND 200),
    category                TEXT CHECK (category IS NULL OR length(category) <= 30),
    occurred_at             TEXT NOT NULL,
    note                    TEXT CHECK (note IS NULL OR length(note) <= 2000),
    version                 INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at              TEXT,
    source                  TEXT NOT NULL CHECK (source IN ('web','windows_capture','windows_detail','mcp')),
    created_source          TEXT NOT NULL CHECK (created_source IN ('web','windows_capture','windows_detail','mcp')),
    credential_id           TEXT REFERENCES mcp_credential(id),
    credential_name_snapshot TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    change_seq              INTEGER NOT NULL,
    CHECK ((source = 'mcp') = (credential_id IS NOT NULL))
);
CREATE INDEX ix_ledger_occurred ON ledger_entry(occurred_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX ix_ledger_change ON ledger_entry(change_seq);

CREATE TABLE finance_config (
    id                     TEXT PRIMARY KEY CHECK (id = 'owner'),
    initial_balance_cents  INTEGER CHECK (initial_balance_cents IS NULL
                              OR initial_balance_cents BETWEEN -99999999999 AND 99999999999),
    updated_at             TEXT NOT NULL,
    change_seq             INTEGER NOT NULL                 -- 参与同步；无 version
);
CREATE INDEX ix_finance_config_change ON finance_config(change_seq);

CREATE TABLE budget (
    id           TEXT PRIMARY KEY CHECK (id = 'owner'),
    amount_cents INTEGER NOT NULL CHECK (amount_cents BETWEEN 1 AND 99999999999),
    start_date   TEXT NOT NULL,
    end_date     TEXT NOT NULL,
    version      INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at   TEXT,                 -- 预留：预算只覆盖写，当前无删除动作
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    change_seq   INTEGER NOT NULL,
    CHECK (end_date >= start_date)
);
CREATE INDEX ix_budget_change ON budget(change_seq);

-- ---------- 健康 ----------

CREATE TABLE health_goal (
    id                     TEXT PRIMARY KEY CHECK (id = 'owner'),
    meal_count_target      INTEGER CHECK (meal_count_target IS NULL OR meal_count_target > 0),
    workout_minutes_target INTEGER CHECK (workout_minutes_target IS NULL
                              OR workout_minutes_target BETWEEN 1 AND 1440),
    updated_at             TEXT NOT NULL,
    change_seq             INTEGER NOT NULL
);
CREATE INDEX ix_health_goal_change ON health_goal(change_seq);

CREATE TABLE meal_record (
    id                      TEXT PRIMARY KEY,
    meal_type               TEXT NOT NULL CHECK (meal_type IN ('breakfast','lunch','dinner','snack')),
    content                 TEXT NOT NULL CHECK (length(trim(content)) BETWEEN 1 AND 500),
    recorded_at             TEXT NOT NULL,
    note                    TEXT CHECK (note IS NULL OR length(note) <= 2000),
    version                 INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at              TEXT,
    source                  TEXT NOT NULL CHECK (source IN ('web','windows_capture','windows_detail','mcp')),
    created_source          TEXT NOT NULL CHECK (created_source IN ('web','windows_capture','windows_detail','mcp')),
    credential_id           TEXT REFERENCES mcp_credential(id),
    credential_name_snapshot TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    change_seq              INTEGER NOT NULL,
    CHECK ((source = 'mcp') = (credential_id IS NOT NULL))
);
CREATE INDEX ix_meal_recorded ON meal_record(recorded_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX ix_meal_change ON meal_record(change_seq);

CREATE TABLE workout_record (
    id                      TEXT PRIMARY KEY,
    workout_type            TEXT NOT NULL CHECK (length(trim(workout_type)) BETWEEN 1 AND 50),
    duration_minutes        INTEGER NOT NULL CHECK (duration_minutes BETWEEN 1 AND 1440),
    recorded_at             TEXT NOT NULL,
    note                    TEXT CHECK (note IS NULL OR length(note) <= 2000),
    version                 INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at              TEXT,
    source                  TEXT NOT NULL CHECK (source IN ('web','windows_capture','windows_detail','mcp')),
    created_source          TEXT NOT NULL CHECK (created_source IN ('web','windows_capture','windows_detail','mcp')),
    credential_id           TEXT REFERENCES mcp_credential(id),
    credential_name_snapshot TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    change_seq              INTEGER NOT NULL,
    CHECK ((source = 'mcp') = (credential_id IS NOT NULL))
);
CREATE INDEX ix_workout_recorded ON workout_record(recorded_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX ix_workout_change ON workout_record(change_seq);

CREATE TABLE weight_record (
    id                      TEXT PRIMARY KEY,
    weight_x10              INTEGER NOT NULL CHECK (weight_x10 BETWEEN 1 AND 5000),  -- 0.1kg
    recorded_at             TEXT NOT NULL,
    version                 INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
    deleted_at              TEXT,
    source                  TEXT NOT NULL CHECK (source IN ('web','windows_capture','windows_detail','mcp')),
    created_source          TEXT NOT NULL CHECK (created_source IN ('web','windows_capture','windows_detail','mcp')),
    credential_id           TEXT REFERENCES mcp_credential(id),
    credential_name_snapshot TEXT,
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    change_seq              INTEGER NOT NULL,
    CHECK ((source = 'mcp') = (credential_id IS NOT NULL))
);
CREATE INDEX ix_weight_recorded ON weight_record(recorded_at DESC, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX ix_weight_change ON weight_record(change_seq);

-- ---------- 模块开关（参与同步，无 version） ----------

CREATE TABLE module_setting (
    module     TEXT PRIMARY KEY CHECK (module IN ('tasks','finance','health')),
    enabled    INTEGER NOT NULL CHECK (enabled IN (0,1)),
    updated_at TEXT NOT NULL,
    change_seq INTEGER NOT NULL
);
CREATE INDEX ix_module_change ON module_setting(change_seq);

-- ---------- 备份与恢复（FR-11，不参与同步） ----------

CREATE TABLE backup_record (
    id                     TEXT PRIMARY KEY,
    file_name              TEXT NOT NULL UNIQUE,
    kind                   TEXT NOT NULL CHECK (kind IN ('manual','pre_restore')),
    size_bytes             INTEGER NOT NULL CHECK (size_bytes >= 0),
    backup_format_version  INTEGER NOT NULL,
    schema_version         INTEGER NOT NULL,
    container              TEXT NOT NULL CHECK (container = 'zip'),
    created_at             TEXT NOT NULL
);

CREATE TABLE backup_config (
    id                 TEXT PRIMARY KEY CHECK (id = 'owner'),
    directory          TEXT NOT NULL,
    previous_directory TEXT,
    updated_at         TEXT NOT NULL
);

-- ---------- 备份/恢复/导出任务（单行同时承载恢复锁与恢复标记） ----------

CREATE TABLE job (
    id               TEXT PRIMARY KEY,
    kind             TEXT NOT NULL CHECK (kind IN ('backup','restore','export')),
    state            TEXT NOT NULL CHECK (state IN ('running','succeeded','failed','restore_failed')),
    progress         INTEGER NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 100),
    backup_id        TEXT REFERENCES backup_record(id),
    result_backup_id TEXT REFERENCES backup_record(id),
    error_code       TEXT,
    error_message    TEXT,
    created_at       TEXT NOT NULL,
    finished_at      TEXT
);
CREATE UNIQUE INDEX ux_job_single_running_restore ON job(kind)
    WHERE kind = 'restore' AND state = 'running';
CREATE INDEX ix_job_created ON job(created_at DESC);

-- ---------- 幂等写入（不自动清理） ----------

CREATE TABLE idempotency_record (
    scope             TEXT NOT NULL,          -- 所有者 + 接口标识
    client_request_id TEXT NOT NULL,
    response_status   INTEGER NOT NULL,
    response_body     TEXT NOT NULL,
    created_at        TEXT NOT NULL,
    PRIMARY KEY (scope, client_request_id)
);
CREATE INDEX ix_idempotency_created ON idempotency_record(created_at);

-- ---------- 变更序号分配器（单行） ----------

CREATE TABLE sync_counter (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    value INTEGER NOT NULL CHECK (value >= 0),
    epoch INTEGER NOT NULL DEFAULT 0 CHECK (epoch >= 0)   -- 恢复成功即 +1
);
INSERT INTO sync_counter (id, value, epoch) VALUES (1, 0, 0);

-- ---------- 初始化单例 ----------

INSERT INTO finance_config (id, initial_balance_cents, updated_at, change_seq) VALUES ('owner', NULL, '1970-01-01T00:00:00Z', 0);
INSERT INTO health_goal (id, meal_count_target, workout_minutes_target, updated_at, change_seq) VALUES ('owner', NULL, NULL, '1970-01-01T00:00:00Z', 0);
INSERT INTO module_setting (module, enabled, updated_at, change_seq) VALUES
    ('tasks', 1, '1970-01-01T00:00:00Z', 0),
    ('finance', 1, '1970-01-01T00:00:00Z', 0),
    ('health', 1, '1970-01-01T00:00:00Z', 0);
