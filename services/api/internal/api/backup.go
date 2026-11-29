package api

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"todo/api/internal/auth"
	"todo/api/internal/db"
	"todo/api/internal/store"
)

const (
	backupFormatVersion = 1
	maxUploadBytes      = 512 << 20
	maxManifestBytes    = 1 << 20
)

var excludedKeys = []string{
	"password_hash", "sessions", "mcp_credentials", "device_binding",
	"backup_record", "job", "backup_config", "idempotency_record",
}

type backupChecksum struct {
	Algorithm string `json:"algorithm"`
	Value     string `json:"value"`
}

type backupManifest struct {
	BackupFormatVersion int            `json:"backupFormatVersion"`
	SchemaVersion       int            `json:"schemaVersion"`
	Tables              []string       `json:"tables"`
	ExcludedKeys        []string       `json:"excludedKeys"`
	Checksum            backupChecksum `json:"checksum"`
	CreatedAt           string         `json:"createdAt"`
}

type backupJSON struct {
	ID                  string `json:"id"`
	FileName            string `json:"fileName"`
	Kind                string `json:"kind"`
	SizeBytes           int64  `json:"sizeBytes"`
	Container           string `json:"container"`
	BackupFormatVersion int    `json:"backupFormatVersion"`
	SchemaVersion       int    `json:"schemaVersion"`
	CreatedAt           string `json:"createdAt"`
}

type jobJSON struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	State          string     `json:"state"`
	Progress       int        `json:"progress"`
	BackupID       *string    `json:"backupId"`
	ResultBackupID *string    `json:"resultBackupId"`
	CreatedAt      string     `json:"createdAt"`
	FinishedAt     *string    `json:"finishedAt"`
	Error          *errorBody `json:"error"`
}

type backupConfigJSON struct {
	Directory         string  `json:"directory"`
	Writable          bool    `json:"writable"`
	PreviousDirectory *string `json:"previousDirectory"`
}

func backupToJSON(rec store.BackupRecord) backupJSON {
	return backupJSON{
		ID:                  rec.ID,
		FileName:            rec.FileName,
		Kind:                rec.Kind,
		SizeBytes:           rec.SizeBytes,
		Container:           rec.Container,
		BackupFormatVersion: rec.BackupFormatVersion,
		SchemaVersion:       rec.SchemaVersion,
		CreatedAt:           rec.CreatedAt,
	}
}

func jobToJSON(job store.Job) jobJSON {
	item := jobJSON{
		ID:             job.ID,
		Kind:           job.Kind,
		State:          job.State,
		Progress:       job.Progress,
		BackupID:       job.BackupID,
		ResultBackupID: job.ResultBackupID,
		CreatedAt:      job.CreatedAt,
		FinishedAt:     job.FinishedAt,
	}
	if job.ErrorCode != nil {
		message := ""
		if job.ErrorMessage != nil {
			message = *job.ErrorMessage
		}
		item.Error = &errorBody{Code: ErrorCode(*job.ErrorCode), Message: message}
	}
	return item
}

// initBackup 在启动时确保备份目录存在且可写，并回滚上次中断的恢复。
func (s *Server) initBackup(ctx context.Context) error {
	defaultDir := filepath.Join(filepath.Dir(s.cfg.DBPath), "backups")
	if _, err := s.store.EnsureBackupConfig(ctx, defaultDir, time.Now().UTC()); err != nil {
		return fmt.Errorf("initialize backup config: %w", err)
	}
	cfg, err := s.store.BackupConfig(ctx)
	if err != nil {
		return fmt.Errorf("read backup config: %w", err)
	}
	if err := ensureWritableDir(cfg.Directory); err != nil {
		return fmt.Errorf("backup directory %q is not writable: %w", cfg.Directory, err)
	}
	return s.recoverInterruptedRestore(ctx)
}

// recoverInterruptedRestore 启动时依据恢复标记与 pre_restore 快照回滚，不留在半恢复状态。
func (s *Server) recoverInterruptedRestore(ctx context.Context) error {
	job, err := s.store.RunningRestoreJob(ctx)
	if err != nil {
		return fmt.Errorf("find interrupted restore: %w", err)
	}
	if job == nil {
		return nil
	}
	rolledBack := false
	if job.ResultBackupID != nil {
		rec, err := s.store.GetBackupRecord(ctx, *job.ResultBackupID)
		if err == nil {
			if path, err := s.resolveBackupPath(ctx, rec); err == nil {
				if err := s.store.RestoreBusinessData(ctx, path, false); err != nil {
					s.logger.Error("rollback interrupted restore failed", "err", err, "job", job.ID)
				} else {
					rolledBack = true
				}
			}
		}
	}
	code := string(CodeRestoreFailed)
	message := "restore was interrupted by a restart; data rolled back to the pre_restore snapshot"
	if !rolledBack {
		message = "restore was interrupted by a restart; rollback snapshot was unavailable"
	}
	if err := s.store.FinishJob(ctx, job.ID, "restore_failed", 100, job.ResultBackupID, &code, &message, s.now()); err != nil {
		return fmt.Errorf("mark interrupted restore failed: %w", err)
	}
	s.logger.Warn("interrupted restore rolled back", "job", job.ID, "rolled_back", rolledBack)
	return nil
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	records, err := s.store.ListBackupRecords(r.Context())
	if err != nil {
		return s.internal(err)
	}
	items := make([]backupJSON, 0, len(records))
	for _, rec := range records {
		items = append(items, backupToJSON(rec))
	}
	directory := ""
	if cfg, err := s.store.BackupConfig(r.Context()); err == nil {
		directory = cfg.Directory
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"items":         items,
		"directoryInfo": directory,
	})
	return nil
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	if s.restoring.Load() {
		return restoreInProgress()
	}
	if !s.backupRunning.CompareAndSwap(false, true) {
		return backupInProgress()
	}

	jobID, err := auth.NewID()
	if err != nil {
		s.backupRunning.Store(false)
		return s.internal(err)
	}
	job := store.Job{
		ID:        jobID,
		Kind:      "backup",
		State:     "running",
		Progress:  0,
		CreatedAt: formatTime(s.now()),
	}
	if err := s.store.CreateJob(r.Context(), job); err != nil {
		s.backupRunning.Store(false)
		return s.internal(err)
	}
	go s.runBackup(jobID)
	writeJSON(w, s.logger, http.StatusAccepted, jobToJSON(job))
	return nil
}

func (s *Server) runBackup(jobID string) {
	defer s.backupRunning.Store(false)
	ctx := context.Background()
	rec, _, err := s.createBackupFile(ctx, "manual")
	if err != nil {
		s.logger.Error("backup failed", "err", err, "job", jobID)
		code := string(CodeInternal)
		message := "backup failed"
		if finishErr := s.store.FinishJob(ctx, jobID, "failed", 100, nil, &code, &message, s.now()); finishErr != nil {
			s.logger.Error("mark backup failed", "err", finishErr, "job", jobID)
		}
		return
	}
	backupID := rec.ID
	if err := s.store.FinishJob(ctx, jobID, "succeeded", 100, &backupID, nil, nil, s.now()); err != nil {
		s.logger.Error("mark backup succeeded", "err", err, "job", jobID)
	}
}

// createBackupFile 生成 zip 备份（数据库一致快照 + manifest.json）并登记备份记录。
func (s *Server) createBackupFile(ctx context.Context, kind string) (store.BackupRecord, string, error) {
	cfg, err := s.store.BackupConfig(ctx)
	if err != nil {
		return store.BackupRecord{}, "", fmt.Errorf("read backup config: %w", err)
	}
	if err := ensureWritableDir(cfg.Directory); err != nil {
		return store.BackupRecord{}, "", err
	}
	id, err := auth.NewID()
	if err != nil {
		return store.BackupRecord{}, "", err
	}
	now := s.now()
	tempDB := filepath.Join(cfg.Directory, ".snapshot-"+id+".db")
	defer os.Remove(tempDB)

	if err := s.store.SnapshotTo(ctx, tempDB); err != nil {
		return store.BackupRecord{}, "", err
	}
	if err := store.SanitizeBackupFile(tempDB); err != nil {
		return store.BackupRecord{}, "", err
	}
	tables, err := store.BackupTableNames(tempDB)
	if err != nil {
		return store.BackupRecord{}, "", err
	}
	checksum, _, err := fileSHA256(tempDB)
	if err != nil {
		return store.BackupRecord{}, "", err
	}
	manifest := backupManifest{
		BackupFormatVersion: backupFormatVersion,
		SchemaVersion:       db.SchemaVersion,
		Tables:              tables,
		ExcludedKeys:        excludedKeys,
		Checksum:            backupChecksum{Algorithm: "sha256", Value: checksum},
		CreatedAt:           formatTime(now),
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return store.BackupRecord{}, "", fmt.Errorf("encode manifest: %w", err)
	}

	fileName := fmt.Sprintf("todo-backup-%s-%s.zip", now.UTC().Format("20060102T150405Z"), id[:8])
	zipPath := filepath.Join(cfg.Directory, fileName)
	if err := writeBackupZip(zipPath, tempDB, manifestBytes); err != nil {
		os.Remove(zipPath)
		return store.BackupRecord{}, "", err
	}
	info, err := os.Stat(zipPath)
	if err != nil {
		os.Remove(zipPath)
		return store.BackupRecord{}, "", fmt.Errorf("stat backup file: %w", err)
	}
	record := store.BackupRecord{
		ID:                  id,
		FileName:            fileName,
		Kind:                kind,
		SizeBytes:           info.Size(),
		BackupFormatVersion: backupFormatVersion,
		SchemaVersion:       db.SchemaVersion,
		Container:           "zip",
		CreatedAt:           formatTime(now),
	}
	if err := s.store.CreateBackupRecord(ctx, record); err != nil {
		os.Remove(zipPath)
		return store.BackupRecord{}, "", err
	}
	return record, zipPath, nil
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	rec, err := s.store.GetBackupRecord(r.Context(), r.PathValue("backupId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	path, err := s.resolveBackupPath(r.Context(), rec)
	if err != nil {
		return notFound()
	}
	file, err := os.Open(path)
	if err != nil {
		return notFound()
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return s.internal(err)
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, rec.FileName))
	http.ServeContent(w, r, rec.FileName, info.ModTime(), file)
	return nil
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	var request struct {
		Confirm bool `json:"confirm"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	if !request.Confirm {
		return validationError("confirm", "confirm must be true")
	}
	rec, err := s.store.GetBackupRecord(r.Context(), r.PathValue("backupId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	path, err := s.resolveBackupPath(r.Context(), rec)
	if err != nil {
		return notFound()
	}
	backupID := rec.ID
	return s.startRestore(w, r, &backupID, path, nil)
}

func (s *Server) handleUploadRestore(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	if s.restoring.Load() {
		return restoreInProgress()
	}
	if s.backupRunning.Load() {
		return backupInProgress()
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+8<<20)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return validationError("file", "request must be multipart/form-data with a backup file")
	}
	defer r.MultipartForm.RemoveAll()
	if value := strings.TrimSpace(r.FormValue("confirm")); value != "true" {
		return validationError("confirm", "confirm must be true")
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		return validationError("file", "file is required")
	}
	defer file.Close()

	temp, err := os.CreateTemp("", "todo-upload-*.zip")
	if err != nil {
		return s.internal(err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	size, err := io.Copy(temp, io.LimitReader(file, maxUploadBytes+1))
	temp.Close()
	if err != nil {
		return validationError("file", "backup file could not be read")
	}
	if size == 0 {
		return validationError("file", "backup file is empty")
	}
	if size > maxUploadBytes {
		return validationError("file", "backup file is too large")
	}
	return s.startRestore(w, r, nil, tempPath, nil)
}

// startRestore 在 202 之前同步拿排他锁、校验文件并生成 pre_restore 快照。
func (s *Server) startRestore(w http.ResponseWriter, r *http.Request, backupID *string, zipPath string, cleanup func()) error {
	if cleanup != nil {
		defer cleanup()
	}
	if s.restoring.Load() {
		return restoreInProgress()
	}
	if s.backupRunning.Load() {
		return backupInProgress()
	}
	if !s.backupMu.TryLock() {
		return restoreInProgress()
	}

	dbPath, apiErr := s.prepareRestoreFile(zipPath)
	if apiErr != nil {
		s.backupMu.Unlock()
		return apiErr
	}

	pre, _, err := s.createBackupFile(r.Context(), "pre_restore")
	if err != nil {
		os.Remove(dbPath)
		s.backupMu.Unlock()
		return s.internal(err)
	}

	jobID, err := auth.NewID()
	if err != nil {
		os.Remove(dbPath)
		s.backupMu.Unlock()
		return s.internal(err)
	}
	preID := pre.ID
	job := store.Job{
		ID:             jobID,
		Kind:           "restore",
		State:          "running",
		Progress:       0,
		BackupID:       backupID,
		ResultBackupID: &preID,
		CreatedAt:      formatTime(s.now()),
	}
	if err := s.store.CreateJob(r.Context(), job); err != nil {
		os.Remove(dbPath)
		s.backupMu.Unlock()
		return s.internal(err)
	}

	s.restoring.Store(true)
	go s.runRestore(jobID, dbPath, pre)
	writeJSON(w, s.logger, http.StatusAccepted, jobToJSON(job))
	return nil
}

func (s *Server) runRestore(jobID, dbPath string, pre store.BackupRecord) {
	ctx := context.Background()
	defer func() {
		os.Remove(dbPath)
		s.restoring.Store(false)
		s.backupMu.Unlock()
	}()

	if err := s.store.RestoreBusinessData(ctx, dbPath, true); err != nil {
		s.logger.Error("restore failed", "err", err, "job", jobID)
		rollbackOK := false
		if prePath, resolveErr := s.resolveBackupPath(ctx, pre); resolveErr != nil {
			s.logger.Error("resolve pre_restore snapshot", "err", resolveErr, "job", jobID)
		} else if rollbackErr := s.store.RestoreBusinessData(ctx, prePath, false); rollbackErr != nil {
			s.logger.Error("rollback restore failed", "err", rollbackErr, "job", jobID)
		} else {
			rollbackOK = true
		}
		code := string(CodeRestoreFailed)
		message := "restore failed; data rolled back to the pre_restore snapshot"
		if !rollbackOK {
			message = "restore failed; rollback from the pre_restore snapshot also failed"
		}
		if err := s.store.FinishJob(ctx, jobID, "restore_failed", 100, &pre.ID, &code, &message, s.now()); err != nil {
			s.logger.Error("mark restore failed", "err", err, "job", jobID)
		}
		return
	}
	if err := s.store.FinishJob(ctx, jobID, "succeeded", 100, &pre.ID, nil, nil, s.now()); err != nil {
		s.logger.Error("mark restore succeeded", "err", err, "job", jobID)
	}
}

// prepareRestoreFile 校验 zip、manifest、格式/schema 版本与校验和，返回解压后的数据库临时文件。
func (s *Server) prepareRestoreFile(zipPath string) (string, *apiError) {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", restoreRejected("format_version")
	}
	defer reader.Close()

	var manifestFile, databaseFile *zip.File
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if file.Name == "manifest.json" {
			manifestFile = file
			continue
		}
		if databaseFile == nil && strings.HasSuffix(strings.ToLower(file.Name), ".db") {
			databaseFile = file
		}
	}
	if manifestFile == nil || databaseFile == nil {
		return "", restoreRejected("manifest_missing")
	}
	if manifestFile.UncompressedSize64 > maxManifestBytes || databaseFile.UncompressedSize64 > maxUploadBytes {
		return "", restoreRejected("manifest_missing")
	}

	manifestReader, err := manifestFile.Open()
	if err != nil {
		return "", restoreRejected("manifest_missing")
	}
	manifestBytes, err := io.ReadAll(io.LimitReader(manifestReader, maxManifestBytes))
	manifestReader.Close()
	if err != nil {
		return "", restoreRejected("manifest_missing")
	}
	var manifest backupManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return "", restoreRejected("manifest_missing")
	}
	if manifest.BackupFormatVersion != backupFormatVersion {
		return "", restoreRejected("format_version")
	}
	if manifest.SchemaVersion != db.SchemaVersion {
		return "", restoreRejected("schema_version")
	}

	databaseReader, err := databaseFile.Open()
	if err != nil {
		return "", restoreRejected("manifest_missing")
	}
	defer databaseReader.Close()
	temp, err := os.CreateTemp("", "todo-restore-*.db")
	if err != nil {
		return "", s.internalError(err)
	}
	tempPath := temp.Name()
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(temp, hash), databaseReader); err != nil {
		temp.Close()
		os.Remove(tempPath)
		return "", restoreRejected("checksum")
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempPath)
		return "", s.internalError(err)
	}
	actual := hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(actual, manifest.Checksum.Value) {
		os.Remove(tempPath)
		return "", restoreRejected("checksum")
	}
	version, err := store.SchemaVersionOf(tempPath)
	if err != nil {
		os.Remove(tempPath)
		return "", restoreRejected("manifest_missing")
	}
	if version != db.SchemaVersion {
		os.Remove(tempPath)
		return "", restoreRejected("schema_version")
	}
	if err := store.SanitizeBackupFile(tempPath); err != nil {
		os.Remove(tempPath)
		return "", restoreRejected("manifest_missing")
	}
	return tempPath, nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	job, err := s.store.GetJob(r.Context(), r.PathValue("jobId"))
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, jobToJSON(job))
	return nil
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	query := r.URL.Query()
	kind := strings.TrimSpace(query.Get("kind"))
	if kind != "" && kind != "backup" && kind != "restore" && kind != "export" {
		return validationError("kind", "kind must be backup, restore or export")
	}
	state := strings.TrimSpace(query.Get("state"))
	if state != "" && state != "running" && state != "succeeded" && state != "failed" && state != "restore_failed" {
		return validationError("state", "state is not supported")
	}
	limit := 20
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 50 {
			return validationError("limit", "limit must be between 1 and 50")
		}
		limit = parsed
	}
	jobs, err := s.store.ListJobs(r.Context(), kind, state, limit)
	if err != nil {
		return s.internal(err)
	}
	items := make([]jobJSON, 0, len(jobs))
	for _, job := range jobs {
		items = append(items, jobToJSON(job))
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) handleGetBackupConfig(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	cfg, err := s.store.BackupConfig(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, backupConfigJSON{
		Directory:         cfg.Directory,
		Writable:          ensureWritableDir(cfg.Directory) == nil,
		PreviousDirectory: cfg.PreviousDirectory,
	})
	return nil
}

func (s *Server) handlePutBackupConfig(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	if s.restoring.Load() {
		return restoreInProgress()
	}
	if s.backupRunning.Load() {
		return backupInProgress()
	}
	var request struct {
		Directory string `json:"directory"`
	}
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}
	directory := strings.TrimSpace(request.Directory)
	if directory == "" {
		return validationError("directory", "directory is required")
	}
	if err := ensureWritableDir(directory); err != nil {
		return &apiError{
			status:  http.StatusUnprocessableEntity,
			code:    CodeValidation,
			message: "directory is not writable",
			field:   stringPointer("directory"),
		}
	}
	cfg, err := s.store.UpdateBackupConfig(r.Context(), directory, s.now())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, backupConfigJSON{
		Directory:         cfg.Directory,
		Writable:          true,
		PreviousDirectory: cfg.PreviousDirectory,
	})
	return nil
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	if s.restoring.Load() {
		return restoreInProgress()
	}
	if format := strings.TrimSpace(r.URL.Query().Get("format")); format != "json" {
		return validationError("format", "format must be json")
	}
	data, err := s.store.ExportSnapshot(r.Context())
	if err != nil {
		return s.internal(err)
	}
	now := s.now()
	payload, err := json.Marshal(map[string]any{
		"exportFormatVersion": 1,
		"schemaVersion":       db.SchemaVersion,
		"exportedAt":          formatTime(now),
		"data":                data,
	})
	if err != nil {
		return s.internal(err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="todo-export-%s.json"`, now.UTC().Format("20060102T150405Z")))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
	return nil
}

func (s *Server) resolveBackupPath(ctx context.Context, rec store.BackupRecord) (string, error) {
	cfg, err := s.store.BackupConfig(ctx)
	if err != nil {
		return "", err
	}
	directories := make([]string, 0, 2)
	if cfg.Directory != "" {
		directories = append(directories, cfg.Directory)
	}
	if cfg.PreviousDirectory != nil && *cfg.PreviousDirectory != "" && *cfg.PreviousDirectory != cfg.Directory {
		directories = append(directories, *cfg.PreviousDirectory)
	}
	for _, directory := range directories {
		path := filepath.Join(directory, rec.FileName)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", os.ErrNotExist
}

func (s *Server) internalError(err error) *apiError {
	s.logger.Error("backup operation failed", "err", err)
	return &apiError{status: http.StatusInternalServerError, code: CodeInternal, message: "internal server error"}
}

func ensureWritableDir(directory string) error {
	if strings.TrimSpace(directory) == "" {
		return errors.New("backup directory is empty")
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".write-check-*")
	if err != nil {
		return err
	}
	name := file.Name()
	file.Close()
	return os.Remove(name)
}

func fileSHA256(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

func writeBackupZip(zipPath, databasePath string, manifest []byte) error {
	out, err := os.OpenFile(zipPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("create backup archive: %w", err)
	}
	writer := zip.NewWriter(out)

	databaseEntry, err := writer.Create("todo.db")
	if err == nil {
		var database *os.File
		database, err = os.Open(databasePath)
		if err == nil {
			_, err = io.Copy(databaseEntry, database)
			database.Close()
		}
	}
	if err != nil {
		writer.Close()
		out.Close()
		return fmt.Errorf("write backup database: %w", err)
	}
	manifestEntry, err := writer.Create("manifest.json")
	if err == nil {
		_, err = manifestEntry.Write(manifest)
	}
	if err != nil {
		writer.Close()
		out.Close()
		return fmt.Errorf("write backup manifest: %w", err)
	}
	if err := writer.Close(); err != nil {
		out.Close()
		return fmt.Errorf("finalize backup archive: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close backup archive: %w", err)
	}
	return nil
}

func stringPointer(value string) *string {
	return &value
}
