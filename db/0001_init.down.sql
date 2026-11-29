-- D-2 回滚脚本（v1.1，2026-11-28 变更单 CR-004）
-- 与 0001_init.up.sql 对应，按依赖倒序删除

PRAGMA foreign_keys = OFF;

DROP TABLE IF EXISTS job;
DROP TABLE IF EXISTS backup_config;
DROP TABLE IF EXISTS sync_counter;
DROP TABLE IF EXISTS idempotency_record;
DROP TABLE IF EXISTS backup_record;
DROP TABLE IF EXISTS module_setting;
DROP TABLE IF EXISTS weight_record;
DROP TABLE IF EXISTS workout_record;
DROP TABLE IF EXISTS meal_record;
DROP TABLE IF EXISTS health_goal;
DROP TABLE IF EXISTS budget;
DROP TABLE IF EXISTS finance_config;
DROP TABLE IF EXISTS ledger_entry;
DROP TABLE IF EXISTS task;
DROP TABLE IF EXISTS project;
DROP TABLE IF EXISTS workspace;
DROP TABLE IF EXISTS mcp_action;
DROP TABLE IF EXISTS mcp_scope;
DROP TABLE IF EXISTS mcp_credential;
DROP TABLE IF EXISTS session;
DROP TABLE IF EXISTS device_binding;
DROP TABLE IF EXISTS owner;

PRAGMA foreign_keys = ON;
