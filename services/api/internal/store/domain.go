package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound          = errors.New("record not found")
	ErrGone              = errors.New("record is deleted")
	ErrVersionConflict   = errors.New("version conflict")
	ErrDuplicateName     = errors.New("duplicate name")
	ErrInvalidProject    = errors.New("invalid project")
	ErrInvalidWorkspace  = errors.New("invalid workspace")
	ErrWorkspaceNotEmpty = errors.New("workspace is not empty")
	ErrProjectNotEmpty   = errors.New("project is not empty")
	ErrSeriesOccurrence  = errors.New("series occurrence already exists")
	ErrIdempotencyFlight = errors.New("idempotency key in flight")
)

type Workspace struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Version   int     `json:"version"`
	DeletedAt *string `json:"deletedAt"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
	ChangeSeq int64   `json:"-"`
}

type Project struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspaceId"`
	Name        string  `json:"name"`
	Version     int     `json:"version"`
	DeletedAt   *string `json:"deletedAt"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	ChangeSeq   int64   `json:"-"`
}

func (s *Store) ModuleEnabled(ctx context.Context, module string) (bool, error) {
	var enabled int
	if err := s.db.QueryRowContext(ctx,
		"SELECT enabled FROM module_setting WHERE module = ?", module).Scan(&enabled); err != nil {
		return false, fmt.Errorf("query %s module: %w", module, err)
	}
	return enabled == 1, nil
}

func (s *Store) TasksModuleEnabled(ctx context.Context) (bool, error) {
	return s.ModuleEnabled(ctx, "tasks")
}

func (s *Store) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM workspace WHERE deleted_at IS NULL ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer rows.Close()

	items := make([]Workspace, 0)
	for rows.Next() {
		item, err := scanWorkspace(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	item, err := scanWorkspace(s.db.QueryRowContext(ctx,
		`SELECT id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM workspace WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	if err != nil {
		return Workspace{}, fmt.Errorf("get workspace: %w", err)
	}
	return item, nil
}

func (s *Store) CreateWorkspace(ctx context.Context, name string, now time.Time) (Workspace, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workspace{}, fmt.Errorf("begin create workspace: %w", err)
	}
	defer tx.Rollback()

	if err := ensureWorkspaceNameFree(ctx, tx, name, ""); err != nil {
		return Workspace{}, err
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Workspace{}, err
	}
	id, err := newID()
	if err != nil {
		return Workspace{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO workspace (id, name, version, deleted_at, created_at, updated_at, change_seq)
		 VALUES (?, ?, 1, NULL, ?, ?, ?)`,
		id, name, timestamp, timestamp, seq); err != nil {
		return Workspace{}, fmt.Errorf("insert workspace: %w", err)
	}
	item, err := scanWorkspace(tx.QueryRowContext(ctx,
		`SELECT id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM workspace WHERE id = ?`, id))
	if err != nil {
		return Workspace{}, fmt.Errorf("reload workspace: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return Workspace{}, fmt.Errorf("commit create workspace: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateWorkspace(ctx context.Context, id string, version int, name string, now time.Time) (Workspace, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workspace{}, fmt.Errorf("begin update workspace: %w", err)
	}
	defer tx.Rollback()

	current, err := getWorkspaceTx(ctx, tx, id)
	if err != nil {
		return Workspace{}, err
	}
	if current.DeletedAt != nil {
		return Workspace{}, ErrNotFound
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	if err := ensureWorkspaceNameFree(ctx, tx, name, id); err != nil {
		return current, err
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Workspace{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE workspace SET name = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		name, storeTime(now), seq, id, version); err != nil {
		return Workspace{}, fmt.Errorf("update workspace: %w", err)
	}
	updated, err := getWorkspaceTx(ctx, tx, id)
	if err != nil {
		return Workspace{}, err
	}
	if err := tx.Commit(); err != nil {
		return Workspace{}, fmt.Errorf("commit update workspace: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteWorkspace(ctx context.Context, id string, version int, now time.Time) (Workspace, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Workspace{}, fmt.Errorf("begin delete workspace: %w", err)
	}
	defer tx.Rollback()

	current, err := getWorkspaceTx(ctx, tx, id)
	if err != nil {
		return Workspace{}, err
	}
	if current.DeletedAt != nil {
		return Workspace{}, ErrNotFound
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	var projects int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM project WHERE workspace_id = ? AND deleted_at IS NULL", id).Scan(&projects); err != nil {
		return Workspace{}, fmt.Errorf("count workspace projects: %w", err)
	}
	if projects > 0 {
		return current, ErrWorkspaceNotEmpty
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Workspace{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE workspace SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`,
		timestamp, timestamp, seq, id, version); err != nil {
		return Workspace{}, fmt.Errorf("delete workspace: %w", err)
	}
	updated, err := getWorkspaceTx(ctx, tx, id)
	if err != nil {
		return Workspace{}, err
	}
	if err := tx.Commit(); err != nil {
		return Workspace{}, fmt.Errorf("commit delete workspace: %w", err)
	}
	return updated, nil
}

func (s *Store) ListProjects(ctx context.Context, workspaceID *string) ([]Project, error) {
	query := `SELECT id, workspace_id, name, version, deleted_at, created_at, updated_at, change_seq
	          FROM project WHERE deleted_at IS NULL`
	args := []any{}
	if workspaceID != nil {
		query += " AND workspace_id = ?"
		args = append(args, *workspaceID)
	}
	query += " ORDER BY created_at ASC, id ASC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	items := make([]Project, 0)
	for rows.Next() {
		item, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// ProjectMatch 用于快速捕获按项目名匹配，带工作区信息供歧义展示。
type ProjectMatch struct {
	ProjectID     string
	ProjectName   string
	WorkspaceID   string
	WorkspaceName string
}

// FindProjectsByName 按名称（忽略大小写与首尾空白）查询未删除项目，跨工作区。
func (s *Store) FindProjectsByName(ctx context.Context, name string) ([]ProjectMatch, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT p.id, p.name, w.id, w.name
		 FROM project p JOIN workspace w ON w.id = p.workspace_id
		 WHERE p.deleted_at IS NULL AND w.deleted_at IS NULL
		   AND trim(p.name) = ? COLLATE NOCASE
		 ORDER BY w.name ASC, p.name ASC`, name)
	if err != nil {
		return nil, fmt.Errorf("find projects by name: %w", err)
	}
	defer rows.Close()

	items := make([]ProjectMatch, 0)
	for rows.Next() {
		var item ProjectMatch
		if err := rows.Scan(&item.ProjectID, &item.ProjectName, &item.WorkspaceID, &item.WorkspaceName); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetProject(ctx context.Context, id string) (Project, error) {
	item, err := scanProject(s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM project WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("get project: %w", err)
	}
	return item, nil
}

func (s *Store) CreateProject(ctx context.Context, workspaceID, name string, now time.Time) (Project, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, fmt.Errorf("begin create project: %w", err)
	}
	defer tx.Rollback()

	if err := ensureWorkspaceUsable(ctx, tx, workspaceID); err != nil {
		return Project{}, err
	}
	if err := ensureProjectNameFree(ctx, tx, workspaceID, name, ""); err != nil {
		return Project{}, err
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Project{}, err
	}
	id, err := newID()
	if err != nil {
		return Project{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO project (id, workspace_id, name, version, deleted_at, created_at, updated_at, change_seq)
		 VALUES (?, ?, ?, 1, NULL, ?, ?, ?)`,
		id, workspaceID, name, timestamp, timestamp, seq); err != nil {
		return Project{}, fmt.Errorf("insert project: %w", err)
	}
	item, err := getProjectTx(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, fmt.Errorf("commit create project: %w", err)
	}
	return item, nil
}

func (s *Store) UpdateProject(ctx context.Context, id string, version int, name, workspaceID *string, now time.Time) (Project, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, fmt.Errorf("begin update project: %w", err)
	}
	defer tx.Rollback()

	current, err := getProjectTx(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	if current.DeletedAt != nil {
		return Project{}, ErrNotFound
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}

	finalName := current.Name
	if name != nil {
		finalName = *name
	}
	finalWorkspace := current.WorkspaceID
	if workspaceID != nil && *workspaceID != current.WorkspaceID {
		if err := ensureWorkspaceUsable(ctx, tx, *workspaceID); err != nil {
			return current, err
		}
		finalWorkspace = *workspaceID
	}
	if err := ensureProjectNameFree(ctx, tx, finalWorkspace, finalName, id); err != nil {
		return current, err
	}

	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Project{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE project SET name = ?, workspace_id = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ? AND deleted_at IS NULL`,
		finalName, finalWorkspace, storeTime(now), seq, id, version); err != nil {
		return Project{}, fmt.Errorf("update project: %w", err)
	}
	updated, err := getProjectTx(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, fmt.Errorf("commit update project: %w", err)
	}
	return updated, nil
}

func (s *Store) DeleteProject(ctx context.Context, id string, version int, now time.Time) (Project, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Project{}, fmt.Errorf("begin delete project: %w", err)
	}
	defer tx.Rollback()

	current, err := getProjectTx(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	if current.DeletedAt != nil {
		return Project{}, ErrNotFound
	}
	if current.Version != version {
		return current, ErrVersionConflict
	}
	var tasks int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM task WHERE project_id = ? AND deleted_at IS NULL", id).Scan(&tasks); err != nil {
		return Project{}, fmt.Errorf("count project tasks: %w", err)
	}
	if tasks > 0 {
		return current, ErrProjectNotEmpty
	}
	seq, err := allocateChangeSeq(ctx, tx)
	if err != nil {
		return Project{}, err
	}
	timestamp := storeTime(now)
	if _, err := tx.ExecContext(ctx,
		`UPDATE project SET deleted_at = ?, version = version + 1, updated_at = ?, change_seq = ?
		 WHERE id = ? AND version = ?`,
		timestamp, timestamp, seq, id, version); err != nil {
		return Project{}, fmt.Errorf("delete project: %w", err)
	}
	updated, err := getProjectTx(ctx, tx, id)
	if err != nil {
		return Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return Project{}, fmt.Errorf("commit delete project: %w", err)
	}
	return updated, nil
}

func ensureWorkspaceUsable(ctx context.Context, tx *sql.Tx, workspaceID string) error {
	var deleted sql.NullString
	err := tx.QueryRowContext(ctx,
		"SELECT deleted_at FROM workspace WHERE id = ?", workspaceID).Scan(&deleted)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && deleted.Valid) {
		return ErrInvalidWorkspace
	}
	if err != nil {
		return fmt.Errorf("query workspace: %w", err)
	}
	return nil
}

func ensureWorkspaceNameFree(ctx context.Context, tx *sql.Tx, name, excludeID string) error {
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM workspace
		 WHERE deleted_at IS NULL AND trim(name) = trim(?) COLLATE NOCASE AND id <> ?`,
		name, excludeID).Scan(&count); err != nil {
		return fmt.Errorf("check workspace name: %w", err)
	}
	if count > 0 {
		return ErrDuplicateName
	}
	return nil
}

func ensureProjectNameFree(ctx context.Context, tx *sql.Tx, workspaceID, name, excludeID string) error {
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM project
		 WHERE deleted_at IS NULL AND workspace_id = ? AND trim(name) = trim(?) COLLATE NOCASE AND id <> ?`,
		workspaceID, name, excludeID).Scan(&count); err != nil {
		return fmt.Errorf("check project name: %w", err)
	}
	if count > 0 {
		return ErrDuplicateName
	}
	return nil
}

func allocateChangeSeq(ctx context.Context, tx *sql.Tx) (int64, error) {
	if _, err := tx.ExecContext(ctx, "UPDATE sync_counter SET value = value + 1 WHERE id = 1"); err != nil {
		return 0, fmt.Errorf("allocate change seq: %w", err)
	}
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT value FROM sync_counter WHERE id = 1").Scan(&seq); err != nil {
		return 0, fmt.Errorf("read change seq: %w", err)
	}
	return seq, nil
}

func getWorkspaceTx(ctx context.Context, tx *sql.Tx, id string) (Workspace, error) {
	item, err := scanWorkspace(tx.QueryRowContext(ctx,
		`SELECT id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM workspace WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	if err != nil {
		return Workspace{}, fmt.Errorf("get workspace: %w", err)
	}
	return item, nil
}

func getProjectTx(ctx context.Context, tx *sql.Tx, id string) (Project, error) {
	item, err := scanProject(tx.QueryRowContext(ctx,
		`SELECT id, workspace_id, name, version, deleted_at, created_at, updated_at, change_seq
		 FROM project WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("get project: %w", err)
	}
	return item, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWorkspace(row rowScanner) (Workspace, error) {
	var item Workspace
	var deleted sql.NullString
	if err := row.Scan(&item.ID, &item.Name, &item.Version, &deleted, &item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq); err != nil {
		return Workspace{}, err
	}
	item.DeletedAt = nullString(deleted)
	return item, nil
}

func scanProject(row rowScanner) (Project, error) {
	var item Project
	var deleted sql.NullString
	if err := row.Scan(&item.ID, &item.WorkspaceID, &item.Name, &item.Version, &deleted,
		&item.CreatedAt, &item.UpdatedAt, &item.ChangeSeq); err != nil {
		return Project{}, err
	}
	item.DeletedAt = nullString(deleted)
	return item, nil
}

func nullString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

func storeTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
