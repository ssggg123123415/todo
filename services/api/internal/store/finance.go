package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type LedgerEntry struct {
	ID             string  `json:"id"`
	Type           string  `json:"type"`
	AmountCents    int64   `json:"amountCents"`
	Content        string  `json:"content"`
	Category       *string `json:"category"`
	OccurredAt     string  `json:"occurredAt"`
	Note           *string `json:"note"`
	Version        int     `json:"version"`
	DeletedAt      *string `json:"deletedAt"`
	Source         string  `json:"source"`
	CreatedSource  string  `json:"createdSource"`
	CredentialName *string `json:"credentialName"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
	ChangeSeq      int64   `json:"-"`
}

type LedgerListQuery struct {
	From     *string
	To       *string
	Type     *string
	Category *string
	Limit    int
	Offset   int
}

type LedgerInput struct {
	Type           string
	AmountCents    int64
	Content        string
	Category       *string
	OccurredAt     string
	Note           *string
	Source         string
	CredentialID   *string
	CredentialName *string
}

type Budget struct {
	AmountCents int64  `json:"amountCents"`
	StartDate   string `json:"startDate"`
	EndDate     string `json:"endDate"`
	Version     int    `json:"version"`
}

type BudgetView struct {
	Status         string `json:"status"`
	AmountCents    int64  `json:"amountCents"`
	SpentCents     *int64 `json:"spentCents"`
	RemainingCents *int64 `json:"remainingCents"`
}

type FinanceAggregate struct {
	BalanceCents *int64      `json:"balanceCents"`
	NeedsSetup   bool        `json:"needsSetup"`
	Budget       *BudgetView `json:"budget"`
}

const ledgerColumns = `id, type, amount_cents, content, category, occurred_at, note,
	version, deleted_at, source, created_source, credential_name_snapshot, created_at, updated_at, change_seq`

func (s *Store) ListLedger(ctx context.Context, query LedgerListQuery) ([]LedgerEntry, error) {
	conditions := []string{"deleted_at IS NULL"}
	args := []any{}
	if query.From != nil {
		conditions = append(conditions, "occurred_at >= ?")
		args = append(args, *query.From)
	}
	if query.To != nil {
		conditions = append(conditions, "occurred_at < ?")
		args = append(args, *query.To)
	}
	if query.Type != nil {
		conditions = append(conditions, "type = ?")
		args = append(args, *query.Type)
	}
	if query.Category != nil {
		conditions = append(conditions, "category = ?")
		args = append(args, *query.Category)
	}
	sqlQuery := "SELECT " + ledgerColumns + " FROM ledger_entry WHERE " +
		joinAnd(conditions) + " ORDER BY occurred_at DESC, id DESC LIMIT ? OFFSET ?"
	args = append(args, query.Limit, query.Offset)

	rows, err := s.db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("list ledger: %w", err)
	}
	defer rows.Close()

	items := make([]LedgerEntry, 0)
	for rows.Next() {
		item, err := scanLedger(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetLedger(ctx context.Context, id string) (LedgerEntry, error) {
	item, err := scanLedger(s.db.QueryRowContext(ctx,
		"SELECT "+ledgerColumns+" FROM ledger_entry WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return LedgerEntry{}, ErrNotFound
	}
	if err != nil {
		return LedgerEntry{}, fmt.Errorf("get ledger: %w", err)
	}
	return item, nil
}

func (s *Store) CreateLedger(ctx context.Context, input LedgerInput, now time.Time) (LedgerEntry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LedgerEntry{}, fmt.Errorf("begin create ledger: %w", err)
	}
	defer tx.Rollback()

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return LedgerEntry{}, err
	}
	id, err := newID()
	if err != nil {
		return LedgerEntry{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO ledger_entry (id, type, amount_cents, content, category, occurred_at, note,
			version, deleted_at, source, created_source, credential_id, credential_name_snapshot,
			created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		id, input.Type, input.AmountCents, input.Content, input.Category, input.OccurredAt, input.Note,
		input.Source, input.Source, input.CredentialID, input.CredentialName, timestamp, timestamp, seq); err != nil {
		return LedgerEntry{}, fmt.Errorf("insert ledger: %w", err)
	}
	item, err := getLedgerTx(ctx, tx, id)
	if err != nil {
		return LedgerEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return LedgerEntry{}, fmt.Errorf("commit create ledger: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateLedger(ctx context.Context, id string, version int, input LedgerInput, now time.Time) (LedgerEntry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LedgerEntry{}, fmt.Errorf("begin update ledger: %w", err)
	}
	defer tx.Rollback()

	current, err := getLedgerTx(ctx, tx, id)
	if err != nil {
		return LedgerEntry{}, err
	}
	if current.DeletedAt != nil {
		return LedgerEntry{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return LedgerEntry{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE ledger_entry SET type = ?, amount_cents = ?, content = ?, category = ?,
			occurred_at = ?, note = ?, source = ?, credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		input.Type, input.AmountCents, input.Content, input.Category,
		input.OccurredAt, input.Note, input.Source, input.CredentialID, input.CredentialName,
		storeTime(now), seq, id, version); err != nil {
		return LedgerEntry{}, fmt.Errorf("update ledger: %w", err)
	}
	updated, err := getLedgerTx(ctx, tx, id)
	if err != nil {
		return LedgerEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return LedgerEntry{}, fmt.Errorf("commit update ledger: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteLedger(ctx context.Context, id string, version int, now time.Time) (LedgerEntry, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return LedgerEntry{}, fmt.Errorf("begin delete ledger: %w", err)
	}
	defer tx.Rollback()

	current, err := getLedgerTx(ctx, tx, id)
	if err != nil {
		return LedgerEntry{}, err
	}
	if current.DeletedAt != nil {
		return LedgerEntry{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return LedgerEntry{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE ledger_entry SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`,
		timestamp, timestamp, seq, id, version); err != nil {
		return LedgerEntry{}, fmt.Errorf("delete ledger: %w", err)
	}
	updated, err := getLedgerTx(ctx, tx, id)
	if err != nil {
		return LedgerEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return LedgerEntry{}, fmt.Errorf("commit delete ledger: %w", err)
	}
	return updated, nil
}

func (s *Store) GetFinanceConfig(ctx context.Context) (*int64, error) {
	var initial sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		"SELECT initial_balance_cents FROM finance_config WHERE id = 'owner'").Scan(&initial); err != nil {
		return nil, fmt.Errorf("get finance config: %w", err)
	}
	if !initial.Valid {
		return nil, nil
	}
	value := initial.Int64
	return &value, nil
}

func (s *Store) PutFinanceConfig(ctx context.Context, initial *int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin put finance config: %w", err)
	}
	defer tx.Rollback()
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE finance_config SET initial_balance_cents = ?, updated_at = ?, change_seq = ? WHERE id = 'owner'",
		initial, storeTime(now), seq); err != nil {
		return fmt.Errorf("update finance config: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit finance config: %w", err)
	}
	return nil
}

func (s *Store) GetBudget(ctx context.Context) (*Budget, error) {
	var budget Budget
	err := s.db.QueryRowContext(ctx,
		"SELECT amount_cents, start_date, end_date, version FROM budget WHERE id = 'owner' AND deleted_at IS NULL").
		Scan(&budget.AmountCents, &budget.StartDate, &budget.EndDate, &budget.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get budget: %w", err)
	}
	return &budget, nil
}

// PutBudget 覆盖唯一预算；已存在时必须携带匹配的 baseVersion。
func (s *Store) PutBudget(ctx context.Context, amount int64, startDate, endDate string, baseVersion *int, now time.Time) (*Budget, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin put budget: %w", err)
	}
	defer tx.Rollback()

	var current Budget
	err = tx.QueryRowContext(ctx,
		"SELECT amount_cents, start_date, end_date, version FROM budget WHERE id = 'owner' AND deleted_at IS NULL").
		Scan(&current.AmountCents, &current.StartDate, &current.EndDate, &current.Version)
	exists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read budget: %w", err)
	}
	if exists && (baseVersion == nil || *baseVersion != current.Version) {
		return &current, ErrVersionConflict
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return nil, err
	}
	timestamp := storeTime(now)
	if exists {
		if _, err := tx.ExecContext(ctx,
			`UPDATE budget SET amount_cents = ?, start_date = ?, end_date = ?,
				version = version + 1, updated_at = ?, change_seq = ? WHERE id = 'owner'`,
			amount, startDate, endDate, timestamp, seq); err != nil {
			return nil, fmt.Errorf("update budget: %w", err)
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO budget (id, amount_cents, start_date, end_date, version, deleted_at,
				created_at, updated_at, change_seq)
			 VALUES ('owner', ?, ?, ?, 1, NULL, ?, ?, ?)`,
			amount, startDate, endDate, timestamp, timestamp, seq); err != nil {
			return nil, fmt.Errorf("insert budget: %w", err)
		}
	}
	var saved Budget
	if err := tx.QueryRowContext(ctx,
		"SELECT amount_cents, start_date, end_date, version FROM budget WHERE id = 'owner'").
		Scan(&saved.AmountCents, &saved.StartDate, &saved.EndDate, &saved.Version); err != nil {
		return nil, fmt.Errorf("reload budget: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit budget: %w", err)
	}
	return &saved, nil
}

// FinanceAggregate 实时计算余额与预算视图；today 与位置用于预算三态与闭区间归属。
func (s *Store) FinanceAggregate(ctx context.Context, today string, location *time.Location) (FinanceAggregate, error) {
	var initial sql.NullInt64
	var delta sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		`SELECT
			(SELECT initial_balance_cents FROM finance_config WHERE id = 'owner'),
			(SELECT SUM(CASE WHEN type = 'income' THEN amount_cents ELSE -amount_cents END)
			 FROM ledger_entry WHERE deleted_at IS NULL)`).
		Scan(&initial, &delta); err != nil {
		return FinanceAggregate{}, fmt.Errorf("query finance aggregate: %w", err)
	}

	aggregate := FinanceAggregate{NeedsSetup: !initial.Valid}
	if initial.Valid {
		balance := initial.Int64 + delta.Int64
		aggregate.BalanceCents = &balance
	}

	budget, err := s.GetBudget(ctx)
	if err != nil {
		return FinanceAggregate{}, err
	}
	if budget != nil {
		view := &BudgetView{AmountCents: budget.AmountCents}
		switch {
		case today < budget.StartDate:
			view.Status = "not_started"
		case today > budget.EndDate:
			view.Status = "ended"
		default:
			view.Status = "active"
			start, err := time.ParseInLocation("2006-01-02", budget.StartDate, location)
			if err != nil {
				return FinanceAggregate{}, fmt.Errorf("parse budget start: %w", err)
			}
			end, err := time.ParseInLocation("2006-01-02", budget.EndDate, location)
			if err != nil {
				return FinanceAggregate{}, fmt.Errorf("parse budget end: %w", err)
			}
			endExclusive := end.AddDate(0, 0, 1)
			var spent int64
			if err := s.db.QueryRowContext(ctx,
				`SELECT COALESCE(SUM(amount_cents), 0) FROM ledger_entry
				 WHERE deleted_at IS NULL AND type = 'expense' AND occurred_at >= ? AND occurred_at < ?`,
				storeTime(start), storeTime(endExclusive)).Scan(&spent); err != nil {
				return FinanceAggregate{}, fmt.Errorf("query budget spent: %w", err)
			}
			remaining := budget.AmountCents - spent
			view.SpentCents = &spent
			view.RemainingCents = &remaining
		}
		aggregate.Budget = view
	}
	return aggregate, nil
}

func getLedgerTx(ctx context.Context, tx *sql.Tx, id string) (LedgerEntry, error) {
	item, err := scanLedger(tx.QueryRowContext(ctx,
		"SELECT "+ledgerColumns+" FROM ledger_entry WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return LedgerEntry{}, ErrNotFound
	}
	if err != nil {
		return LedgerEntry{}, fmt.Errorf("get ledger: %w", err)
	}
	return item, nil
}

func scanLedger(row rowScanner) (LedgerEntry, error) {
	var item LedgerEntry
	var category, note, deletedAt, credentialName sql.NullString
	if err := row.Scan(
		&item.ID, &item.Type, &item.AmountCents, &item.Content, &category, &item.OccurredAt, &note,
		&item.Version, &deletedAt, &item.Source, &item.CreatedSource, &credentialName,
		&item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq,
	); err != nil {
		return LedgerEntry{}, err
	}
	item.Category = nullString(category)
	item.Note = nullString(note)
	item.DeletedAt = nullString(deletedAt)
	item.CredentialName = nullString(credentialName)
	return item, nil
}

func joinAnd(conditions []string) string {
	result := ""
	for i, condition := range conditions {
		if i > 0 {
			result += " AND "
		}
		result += condition
	}
	return result
}
