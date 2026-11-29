package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type MealRecord struct {
	ID             string  `json:"id"`
	MealType       string  `json:"mealType"`
	Content        string  `json:"content"`
	RecordedAt     string  `json:"recordedAt"`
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

type WorkoutRecord struct {
	ID              string  `json:"id"`
	WorkoutType     string  `json:"workoutType"`
	DurationMinutes int64   `json:"durationMinutes"`
	RecordedAt      string  `json:"recordedAt"`
	Note            *string `json:"note"`
	Version         int     `json:"version"`
	DeletedAt       *string `json:"deletedAt"`
	Source          string  `json:"source"`
	CreatedSource   string  `json:"createdSource"`
	CredentialName  *string `json:"credentialName"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
	ChangeSeq       int64   `json:"-"`
}

type WeightRecord struct {
	ID             string  `json:"id"`
	WeightX10      int64   `json:"weightX10"`
	RecordedAt     string  `json:"recordedAt"`
	Version        int     `json:"version"`
	DeletedAt      *string `json:"deletedAt"`
	Source         string  `json:"source"`
	CreatedSource  string  `json:"createdSource"`
	CredentialName *string `json:"credentialName"`
	CreatedAt      string  `json:"createdAt"`
	UpdatedAt      string  `json:"updatedAt"`
	ChangeSeq      int64   `json:"-"`
}

type HealthGoal struct {
	MealCountTarget      *int64 `json:"mealCountTarget"`
	WorkoutMinutesTarget *int64 `json:"workoutMinutesTarget"`
}

type HealthActuals struct {
	MealCount              int64
	WorkoutMinutes         int64
	LatestWeightX10        *int64
	LatestWeightRecordedAt *string
}

type HealthRecordQuery struct {
	From   *string
	To     *string
	Limit  int
	Offset int
}

const mealColumns = `id, meal_type, content, recorded_at, note, version, deleted_at,
	source, created_source, credential_name_snapshot, created_at, updated_at, change_seq`

const workoutColumns = `id, workout_type, duration_minutes, recorded_at, note, version, deleted_at,
	source, created_source, credential_name_snapshot, created_at, updated_at, change_seq`

const weightColumns = `id, weight_x10, recorded_at, version, deleted_at,
	source, created_source, credential_name_snapshot, created_at, updated_at, change_seq`

func (s *Store) ListMeals(ctx context.Context, query HealthRecordQuery) ([]MealRecord, error) {
	where, args := recordWhere(query.From, query.To)
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+mealColumns+" FROM meal_record WHERE "+where+
			" ORDER BY recorded_at DESC, id DESC LIMIT ? OFFSET ?", append(args, query.Limit, query.Offset)...)
	if err != nil {
		return nil, fmt.Errorf("list meals: %w", err)
	}
	defer rows.Close()
	items := make([]MealRecord, 0)
	for rows.Next() {
		item, err := scanMeal(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) CreateMeal(ctx context.Context, mealType, content, recordedAt string, note *string, source string, credentialID, credentialName *string, now time.Time) (MealRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MealRecord{}, fmt.Errorf("begin create meal: %w", err)
	}
	defer tx.Rollback()
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return MealRecord{}, err
	}
	id, err := newID()
	if err != nil {
		return MealRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meal_record (id, meal_type, content, recorded_at, note, version, deleted_at,
			source, created_source, credential_id, credential_name_snapshot, created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		id, mealType, content, recordedAt, note, source, source, credentialID, credentialName, timestamp, timestamp, seq); err != nil {
		return MealRecord{}, fmt.Errorf("insert meal: %w", err)
	}
	item, err := getMealTx(ctx, tx, id)
	if err != nil {
		return MealRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return MealRecord{}, fmt.Errorf("commit meal: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateMeal(ctx context.Context, id string, version int, mealType, content, recordedAt string, note *string, source string, credentialID, credentialName *string, now time.Time) (MealRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MealRecord{}, fmt.Errorf("begin update meal: %w", err)
	}
	defer tx.Rollback()
	current, err := getMealTx(ctx, tx, id)
	if err != nil {
		return MealRecord{}, err
	}
	if current.DeletedAt != nil {
		return MealRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return MealRecord{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE meal_record SET meal_type = ?, content = ?, recorded_at = ?, note = ?,
			source = ?, credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		mealType, content, recordedAt, note, source, credentialID, credentialName, storeTime(now), seq, id, version); err != nil {
		return MealRecord{}, fmt.Errorf("update meal: %w", err)
	}
	updated, err := getMealTx(ctx, tx, id)
	if err != nil {
		return MealRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return MealRecord{}, fmt.Errorf("commit update meal: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteMeal(ctx context.Context, id string, version int, now time.Time) (MealRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return MealRecord{}, fmt.Errorf("begin delete meal: %w", err)
	}
	defer tx.Rollback()
	current, err := getMealTx(ctx, tx, id)
	if err != nil {
		return MealRecord{}, err
	}
	if current.DeletedAt != nil {
		return MealRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return MealRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE meal_record SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`, timestamp, timestamp, seq, id, version); err != nil {
		return MealRecord{}, fmt.Errorf("delete meal: %w", err)
	}
	updated, err := getMealTx(ctx, tx, id)
	if err != nil {
		return MealRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return MealRecord{}, fmt.Errorf("commit delete meal: %w", err)
	}
	return updated, nil
}

func (s *Store) ListWorkouts(ctx context.Context, query HealthRecordQuery) ([]WorkoutRecord, error) {
	where, args := recordWhere(query.From, query.To)
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+workoutColumns+" FROM workout_record WHERE "+where+
			" ORDER BY recorded_at DESC, id DESC LIMIT ? OFFSET ?", append(args, query.Limit, query.Offset)...)
	if err != nil {
		return nil, fmt.Errorf("list workouts: %w", err)
	}
	defer rows.Close()
	items := make([]WorkoutRecord, 0)
	for rows.Next() {
		item, err := scanWorkout(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) CreateWorkout(ctx context.Context, workoutType string, duration int64, recordedAt string, note *string, source string, credentialID, credentialName *string, now time.Time) (WorkoutRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkoutRecord{}, fmt.Errorf("begin create workout: %w", err)
	}
	defer tx.Rollback()
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WorkoutRecord{}, err
	}
	id, err := newID()
	if err != nil {
		return WorkoutRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workout_record (id, workout_type, duration_minutes, recorded_at, note, version, deleted_at,
			source, created_source, credential_id, credential_name_snapshot, created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		id, workoutType, duration, recordedAt, note, source, source, credentialID, credentialName, timestamp, timestamp, seq); err != nil {
		return WorkoutRecord{}, fmt.Errorf("insert workout: %w", err)
	}
	item, err := getWorkoutTx(ctx, tx, id)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WorkoutRecord{}, fmt.Errorf("commit workout: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateWorkout(ctx context.Context, id string, version int, workoutType string, duration int64, recordedAt string, note *string, source string, credentialID, credentialName *string, now time.Time) (WorkoutRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkoutRecord{}, fmt.Errorf("begin update workout: %w", err)
	}
	defer tx.Rollback()
	current, err := getWorkoutTx(ctx, tx, id)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if current.DeletedAt != nil {
		return WorkoutRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE workout_record SET workout_type = ?, duration_minutes = ?, recorded_at = ?, note = ?,
			source = ?, credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		workoutType, duration, recordedAt, note, source, credentialID, credentialName, storeTime(now), seq, id, version); err != nil {
		return WorkoutRecord{}, fmt.Errorf("update workout: %w", err)
	}
	updated, err := getWorkoutTx(ctx, tx, id)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WorkoutRecord{}, fmt.Errorf("commit update workout: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteWorkout(ctx context.Context, id string, version int, now time.Time) (WorkoutRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkoutRecord{}, fmt.Errorf("begin delete workout: %w", err)
	}
	defer tx.Rollback()
	current, err := getWorkoutTx(ctx, tx, id)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if current.DeletedAt != nil {
		return WorkoutRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WorkoutRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE workout_record SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`, timestamp, timestamp, seq, id, version); err != nil {
		return WorkoutRecord{}, fmt.Errorf("delete workout: %w", err)
	}
	updated, err := getWorkoutTx(ctx, tx, id)
	if err != nil {
		return WorkoutRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WorkoutRecord{}, fmt.Errorf("commit delete workout: %w", err)
	}
	return updated, nil
}

func (s *Store) ListWeights(ctx context.Context, query HealthRecordQuery) ([]WeightRecord, error) {
	where, args := recordWhere(query.From, query.To)
	rows, err := s.db.QueryContext(ctx,
		"SELECT "+weightColumns+" FROM weight_record WHERE "+where+
			" ORDER BY recorded_at DESC, id DESC LIMIT ? OFFSET ?", append(args, query.Limit, query.Offset)...)
	if err != nil {
		return nil, fmt.Errorf("list weights: %w", err)
	}
	defer rows.Close()
	items := make([]WeightRecord, 0)
	for rows.Next() {
		item, err := scanWeight(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) CreateWeight(ctx context.Context, weightX10 int64, recordedAt string, source string, credentialID, credentialName *string, now time.Time) (WeightRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WeightRecord{}, fmt.Errorf("begin create weight: %w", err)
	}
	defer tx.Rollback()
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WeightRecord{}, err
	}
	id, err := newID()
	if err != nil {
		return WeightRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO weight_record (id, weight_x10, recorded_at, version, deleted_at,
			source, created_source, credential_id, credential_name_snapshot, created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, 1, NULL, ?, ?, ?, ?, ?, ?, ?)`,
		id, weightX10, recordedAt, source, source, credentialID, credentialName, timestamp, timestamp, seq); err != nil {
		return WeightRecord{}, fmt.Errorf("insert weight: %w", err)
	}
	item, err := getWeightTx(ctx, tx, id)
	if err != nil {
		return WeightRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WeightRecord{}, fmt.Errorf("commit weight: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateWeight(ctx context.Context, id string, version int, weightX10 int64, recordedAt string, source string, credentialID, credentialName *string, now time.Time) (WeightRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WeightRecord{}, fmt.Errorf("begin update weight: %w", err)
	}
	defer tx.Rollback()
	current, err := getWeightTx(ctx, tx, id)
	if err != nil {
		return WeightRecord{}, err
	}
	if current.DeletedAt != nil {
		return WeightRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WeightRecord{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE weight_record SET weight_x10 = ?, recorded_at = ?,
			source = ?, credential_id = ?, credential_name_snapshot = ?,
			version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		weightX10, recordedAt, source, credentialID, credentialName, storeTime(now), seq, id, version); err != nil {
		return WeightRecord{}, fmt.Errorf("update weight: %w", err)
	}
	updated, err := getWeightTx(ctx, tx, id)
	if err != nil {
		return WeightRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WeightRecord{}, fmt.Errorf("commit update weight: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteWeight(ctx context.Context, id string, version int, now time.Time) (WeightRecord, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WeightRecord{}, fmt.Errorf("begin delete weight: %w", err)
	}
	defer tx.Rollback()
	current, err := getWeightTx(ctx, tx, id)
	if err != nil {
		return WeightRecord{}, err
	}
	if current.DeletedAt != nil {
		return WeightRecord{}, ErrGone
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return WeightRecord{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE weight_record SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`, timestamp, timestamp, seq, id, version); err != nil {
		return WeightRecord{}, fmt.Errorf("delete weight: %w", err)
	}
	updated, err := getWeightTx(ctx, tx, id)
	if err != nil {
		return WeightRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return WeightRecord{}, fmt.Errorf("commit delete weight: %w", err)
	}
	return updated, nil
}

func (s *Store) GetHealthGoal(ctx context.Context) (HealthGoal, error) {
	var goal HealthGoal
	var meal, workout sql.NullInt64
	if err := s.db.QueryRowContext(ctx,
		"SELECT meal_count_target, workout_minutes_target FROM health_goal WHERE id = 'owner'").
		Scan(&meal, &workout); err != nil {
		return HealthGoal{}, fmt.Errorf("get health goal: %w", err)
	}
	if meal.Valid {
		goal.MealCountTarget = &meal.Int64
	}
	if workout.Valid {
		goal.WorkoutMinutesTarget = &workout.Int64
	}
	return goal, nil
}

func (s *Store) PutHealthGoal(ctx context.Context, meal, workout *int64, now time.Time) (HealthGoal, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return HealthGoal{}, fmt.Errorf("begin put health goal: %w", err)
	}
	defer tx.Rollback()
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return HealthGoal{}, err
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE health_goal SET meal_count_target = ?, workout_minutes_target = ?, updated_at = ?, change_seq = ? WHERE id = 'owner'",
		meal, workout, storeTime(now), seq); err != nil {
		return HealthGoal{}, fmt.Errorf("update health goal: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return HealthGoal{}, fmt.Errorf("commit health goal: %w", err)
	}
	return HealthGoal{MealCountTarget: meal, WorkoutMinutesTarget: workout}, nil
}

func (s *Store) HealthActuals(ctx context.Context, from, to string) (HealthActuals, error) {
	var actuals HealthActuals
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM meal_record
		 WHERE deleted_at IS NULL AND recorded_at >= ? AND recorded_at < ?`, from, to).
		Scan(&actuals.MealCount); err != nil {
		return HealthActuals{}, fmt.Errorf("count meals: %w", err)
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(duration_minutes), 0) FROM workout_record
		 WHERE deleted_at IS NULL AND recorded_at >= ? AND recorded_at < ?`, from, to).
		Scan(&actuals.WorkoutMinutes); err != nil {
		return HealthActuals{}, fmt.Errorf("sum workouts: %w", err)
	}
	var weightX10 sql.NullInt64
	var recordedAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT weight_x10, recorded_at FROM weight_record
		 WHERE deleted_at IS NULL ORDER BY recorded_at DESC, id DESC LIMIT 1`).
		Scan(&weightX10, &recordedAt)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return HealthActuals{}, fmt.Errorf("latest weight: %w", err)
	}
	if weightX10.Valid {
		value := weightX10.Int64
		timestamp := recordedAt.String
		actuals.LatestWeightX10 = &value
		actuals.LatestWeightRecordedAt = &timestamp
	}
	return actuals, nil
}

func recordWhere(from, to *string) (string, []any) {
	where := "deleted_at IS NULL"
	args := []any{}
	if from != nil {
		where += " AND recorded_at >= ?"
		args = append(args, *from)
	}
	if to != nil {
		where += " AND recorded_at < ?"
		args = append(args, *to)
	}
	return where, args
}

func (s *Store) GetMeal(ctx context.Context, id string) (MealRecord, error) {
	item, err := scanMeal(s.db.QueryRowContext(ctx, "SELECT "+mealColumns+" FROM meal_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return MealRecord{}, ErrNotFound
	}
	if err != nil {
		return MealRecord{}, fmt.Errorf("get meal: %w", err)
	}
	return item, nil
}

func (s *Store) GetWorkout(ctx context.Context, id string) (WorkoutRecord, error) {
	item, err := scanWorkout(s.db.QueryRowContext(ctx, "SELECT "+workoutColumns+" FROM workout_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return WorkoutRecord{}, ErrNotFound
	}
	if err != nil {
		return WorkoutRecord{}, fmt.Errorf("get workout: %w", err)
	}
	return item, nil
}

func (s *Store) GetWeight(ctx context.Context, id string) (WeightRecord, error) {
	item, err := scanWeight(s.db.QueryRowContext(ctx, "SELECT "+weightColumns+" FROM weight_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return WeightRecord{}, ErrNotFound
	}
	if err != nil {
		return WeightRecord{}, fmt.Errorf("get weight: %w", err)
	}
	return item, nil
}

func getMealTx(ctx context.Context, tx *sql.Tx, id string) (MealRecord, error) {
	item, err := scanMeal(tx.QueryRowContext(ctx, "SELECT "+mealColumns+" FROM meal_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return MealRecord{}, ErrNotFound
	}
	if err != nil {
		return MealRecord{}, fmt.Errorf("get meal: %w", err)
	}
	return item, nil
}

func getWorkoutTx(ctx context.Context, tx *sql.Tx, id string) (WorkoutRecord, error) {
	item, err := scanWorkout(tx.QueryRowContext(ctx, "SELECT "+workoutColumns+" FROM workout_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return WorkoutRecord{}, ErrNotFound
	}
	if err != nil {
		return WorkoutRecord{}, fmt.Errorf("get workout: %w", err)
	}
	return item, nil
}

func getWeightTx(ctx context.Context, tx *sql.Tx, id string) (WeightRecord, error) {
	item, err := scanWeight(tx.QueryRowContext(ctx, "SELECT "+weightColumns+" FROM weight_record WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return WeightRecord{}, ErrNotFound
	}
	if err != nil {
		return WeightRecord{}, fmt.Errorf("get weight: %w", err)
	}
	return item, nil
}

func scanMeal(row rowScanner) (MealRecord, error) {
	var item MealRecord
	var note, deletedAt, credentialName sql.NullString
	if err := row.Scan(&item.ID, &item.MealType, &item.Content, &item.RecordedAt, &note,
		&item.Version, &deletedAt, &item.Source, &item.CreatedSource, &credentialName,
		&item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq); err != nil {
		return MealRecord{}, err
	}
	item.Note = nullString(note)
	item.DeletedAt = nullString(deletedAt)
	item.CredentialName = nullString(credentialName)
	return item, nil
}

func scanWorkout(row rowScanner) (WorkoutRecord, error) {
	var item WorkoutRecord
	var note, deletedAt, credentialName sql.NullString
	if err := row.Scan(&item.ID, &item.WorkoutType, &item.DurationMinutes, &item.RecordedAt, &note,
		&item.Version, &deletedAt, &item.Source, &item.CreatedSource, &credentialName,
		&item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq); err != nil {
		return WorkoutRecord{}, err
	}
	item.Note = nullString(note)
	item.DeletedAt = nullString(deletedAt)
	item.CredentialName = nullString(credentialName)
	return item, nil
}

func scanWeight(row rowScanner) (WeightRecord, error) {
	var item WeightRecord
	var deletedAt, credentialName sql.NullString
	if err := row.Scan(&item.ID, &item.WeightX10, &item.RecordedAt, &item.Version, &deletedAt,
		&item.Source, &item.CreatedSource, &credentialName,
		&item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq); err != nil {
		return WeightRecord{}, err
	}
	item.DeletedAt = nullString(deletedAt)
	item.CredentialName = nullString(credentialName)
	return item, nil
}
