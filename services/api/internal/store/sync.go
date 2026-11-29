package store

import (
	"context"
	"database/sql"
	"fmt"
)

// SyncChange 是增量拉取的一条变更；删除为墓碑，Entity 为 nil。
type SyncChange struct {
	EntityType string
	EntityID   string
	Op         string
	ChangeSeq  int64
	Version    *int64
	Entity     any
}

const pullChangesQuery = `
SELECT 'workspace', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM workspace WHERE change_seq > ?
UNION ALL
SELECT 'project', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM project WHERE change_seq > ?
UNION ALL
SELECT 'task', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM task WHERE change_seq > ?
UNION ALL
SELECT 'ledgerEntry', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM ledger_entry WHERE change_seq > ?
UNION ALL
SELECT 'budget', 'owner', change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM budget WHERE change_seq > ?
UNION ALL
SELECT 'financeConfig', 'owner', change_seq, NULL, 0
  FROM finance_config WHERE change_seq > ?
UNION ALL
SELECT 'mealRecord', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM meal_record WHERE change_seq > ?
UNION ALL
SELECT 'workoutRecord', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM workout_record WHERE change_seq > ?
UNION ALL
SELECT 'weightRecord', id, change_seq, version, CASE WHEN deleted_at IS NULL THEN 0 ELSE 1 END
  FROM weight_record WHERE change_seq > ?
UNION ALL
SELECT 'healthGoal', 'owner', change_seq, NULL, 0
  FROM health_goal WHERE change_seq > ?
UNION ALL
SELECT 'moduleSetting', module, change_seq, NULL, 0
  FROM module_setting WHERE change_seq > ?
ORDER BY 3 ASC, 1 ASC, 2 ASC
LIMIT ?`

// SyncSeq 返回当前已分配的最大变更序号。
func (s *Store) SyncSeq(ctx context.Context) (int64, error) {
	var value int64
	if err := s.db.QueryRowContext(ctx,
		"SELECT value FROM sync_counter WHERE id = 1").Scan(&value); err != nil {
		return 0, fmt.Errorf("read sync counter: %w", err)
	}
	return value, nil
}

// SyncEpoch 返回同步纪元；恢复成功时加 1。
func (s *Store) SyncEpoch(ctx context.Context) (int64, error) {
	var epoch int64
	if err := s.db.QueryRowContext(ctx,
		"SELECT epoch FROM sync_counter WHERE id = 1").Scan(&epoch); err != nil {
		return 0, fmt.Errorf("read sync epoch: %w", err)
	}
	return epoch, nil
}

// PullChanges 按 changeSeq 升序返回一页变更，返回本页最大序号与是否还有更多。
func (s *Store) PullChanges(ctx context.Context, sinceSeq int64, limit int) ([]SyncChange, int64, bool, error) {
	rows, err := s.db.QueryContext(ctx, pullChangesQuery,
		sinceSeq, sinceSeq, sinceSeq, sinceSeq, sinceSeq, sinceSeq,
		sinceSeq, sinceSeq, sinceSeq, sinceSeq, sinceSeq, limit+1)
	if err != nil {
		return nil, 0, false, fmt.Errorf("pull changes: %w", err)
	}

	type rawChange struct {
		entityType string
		entityID   string
		changeSeq  int64
		version    *int64
		deleted    bool
	}
	raw := make([]rawChange, 0, limit)
	hasMore := false
	for rows.Next() {
		if len(raw) == limit {
			hasMore = true
			break
		}
		var item rawChange
		var version sql.NullInt64
		var deleted int
		if err := rows.Scan(&item.entityType, &item.entityID, &item.changeSeq, &version, &deleted); err != nil {
			rows.Close()
			return nil, 0, false, fmt.Errorf("scan change: %w", err)
		}
		if version.Valid {
			value := version.Int64
			item.version = &value
		}
		item.deleted = deleted == 1
		raw = append(raw, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, 0, false, fmt.Errorf("iterate changes: %w", err)
	}
	// 先关闭结果集再逐条取实体，避免单连接 SQLite 上的嵌套查询互等。
	rows.Close()

	changes := make([]SyncChange, 0, len(raw))
	nextSeq := sinceSeq
	for _, item := range raw {
		change := SyncChange{
			EntityType: item.entityType,
			EntityID:   item.entityID,
			ChangeSeq:  item.changeSeq,
			Version:    item.version,
			Op:         "upsert",
		}
		if item.deleted {
			change.Op = "delete"
		} else {
			entity, err := s.loadSyncEntity(ctx, item.entityType, item.entityID)
			if err != nil {
				return nil, 0, false, err
			}
			change.Entity = entity
		}
		changes = append(changes, change)
		nextSeq = change.ChangeSeq
	}
	return changes, nextSeq, hasMore, nil
}

func (s *Store) loadSyncEntity(ctx context.Context, entityType, entityID string) (any, error) {
	switch entityType {
	case "workspace":
		return s.GetWorkspace(ctx, entityID)
	case "project":
		return s.GetProject(ctx, entityID)
	case "task":
		return s.GetTask(ctx, entityID)
	case "ledgerEntry":
		return s.GetLedger(ctx, entityID)
	case "budget":
		return s.GetBudget(ctx)
	case "financeConfig":
		value, err := s.GetFinanceConfig(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"initialBalanceCents": value}, nil
	case "mealRecord":
		return s.GetMeal(ctx, entityID)
	case "workoutRecord":
		return s.GetWorkout(ctx, entityID)
	case "weightRecord":
		return s.GetWeight(ctx, entityID)
	case "healthGoal":
		return s.GetHealthGoal(ctx)
	case "moduleSetting":
		return s.GetModule(ctx, entityID)
	default:
		return nil, fmt.Errorf("unknown sync entity type: %s", entityType)
	}
}
