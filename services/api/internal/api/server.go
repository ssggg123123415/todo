package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"todo/api/internal/config"
	"todo/api/internal/store"
)

type Server struct {
	cfg     config.Config
	store   *store.Store
	logger  *slog.Logger
	limiter *rateLimiter
	lockout *loginLockout
	openapi []byte
	version string

	// credentialLimiter 按凭据限流，默认 60 次/分钟（D-5 §四）。
	credentialLimiter *credentialLimiter

	// backupMu 由 /sync/push 批量持共享锁、恢复持排他锁；恢复用 TryLock，拿不到立即 409。
	backupMu      sync.RWMutex
	restoring     atomic.Bool
	backupRunning atomic.Bool
}

func New(cfg config.Config, st *store.Store, logger *slog.Logger, version string) (*Server, error) {
	spec, err := os.ReadFile(cfg.OpenAPIPath)
	if err != nil {
		return nil, fmt.Errorf("read openapi spec %s: %w", cfg.OpenAPIPath, err)
	}
	if version == "" {
		version = "dev"
	}
	server := &Server{
		cfg:               cfg,
		store:             st,
		logger:            logger,
		limiter:           newRateLimiter(cfg.GlobalRatePerMinute),
		lockout:           newLoginLockout(),
		openapi:           spec,
		version:           version,
		credentialLimiter: newCredentialLimiter(),
	}
	if err := server.initBackup(context.Background()); err != nil {
		return nil, err
	}
	return server, nil
}

func (s *Server) Handler() http.Handler {
	apiMux := http.NewServeMux()
	apiMux.Handle("/api/healthz", s.dispatch(versionNone, map[string]handlerFunc{
		http.MethodGet: s.handleHealth,
	}))
	apiMux.Handle("/api/bootstrap", s.dispatch(versionOptional, map[string]handlerFunc{
		http.MethodGet: s.handleBootstrap,
	}))
	apiMux.Handle("/api/setup", s.dispatch(versionOptional, map[string]handlerFunc{
		http.MethodPost: s.handleSetup,
	}))
	apiMux.Handle("/api/auth/login", s.dispatch(versionOptional, map[string]handlerFunc{
		http.MethodPost: s.handleLogin,
	}))
	apiMux.Handle("/api/auth/logout", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleLogout,
	}))
	apiMux.Handle("/api/auth/session", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleCurrentSession,
	}))

	apiMux.Handle("/api/device", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetDevice,
	}))
	apiMux.Handle("/api/device/bind", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleBindDevice,
	}))
	apiMux.Handle("/api/device/unbind-requests", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleRequestUnbind,
	}))
	apiMux.Handle("/api/device/unbind-requests/current", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodDelete: s.handleCancelUnbind,
	}))
	apiMux.Handle("/api/device/unbind-confirmations", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleConfirmUnbind,
	}))

	apiMux.Handle("/api/workspaces", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListWorkspaces,
		http.MethodPost: s.idempotent("workspaces:create", s.handleCreateWorkspace),
	}))
	apiMux.Handle("/api/workspaces/{workspaceId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:    s.handleGetWorkspace,
		http.MethodPatch:  s.idempotent("workspaces:update", s.handleUpdateWorkspace),
		http.MethodDelete: s.handleDeleteWorkspace,
	}))
	apiMux.Handle("/api/projects", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListProjects,
		http.MethodPost: s.idempotent("projects:create", s.handleCreateProject),
	}))
	apiMux.Handle("/api/projects/{projectId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:    s.handleGetProject,
		http.MethodPatch:  s.idempotent("projects:update", s.handleUpdateProject),
		http.MethodDelete: s.handleDeleteProject,
	}))
	apiMux.Handle("/api/tasks", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListTasks,
		http.MethodPost: s.idempotent("tasks:create", s.handleCreateTask),
	}))
	apiMux.Handle("/api/tasks/{taskId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:    s.handleGetTask,
		http.MethodPatch:  s.idempotent("tasks:update", s.handleUpdateTask),
		http.MethodDelete: s.handleDeleteTask,
	}))
	apiMux.Handle("/api/tasks/{taskId}/complete", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleCompleteTask,
	}))
	apiMux.Handle("/api/tasks/{taskId}/reopen", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.idempotent("tasks:reopen", s.handleReopenTask),
	}))

	apiMux.Handle("/api/capture/parse", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleCaptureParse,
	}))
	apiMux.Handle("/api/capture/commit", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.idempotent("capture:commit", s.handleCaptureCommit),
	}))
	apiMux.Handle("/api/sync/pull", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleSyncPull,
	}))
	apiMux.Handle("/api/sync/push", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.handleSyncPush,
	}))
	apiMux.Handle("/api/today", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleToday,
	}))
	apiMux.Handle("/api/ledger", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListLedger,
		http.MethodPost: s.idempotent("ledger:create", s.handleCreateLedger),
	}))
	apiMux.Handle("/api/ledger/{entryId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:    s.handleGetLedger,
		http.MethodPatch:  s.idempotent("ledger:update", s.handleUpdateLedger),
		http.MethodDelete: s.handleDeleteLedger,
	}))
	apiMux.Handle("/api/finance/config", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetFinanceConfig,
		http.MethodPut: s.idempotent("finance:config", s.handlePutFinanceConfig),
	}))
	apiMux.Handle("/api/finance/budget", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetBudget,
		http.MethodPut: s.idempotent("finance:budget", s.handlePutBudget),
	}))
	apiMux.Handle("/api/finance/summary", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleFinanceSummary,
	}))
	apiMux.Handle("/api/health/meals", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListMeals,
		http.MethodPost: s.idempotent("health:meals:create", s.handleCreateMeal),
	}))
	apiMux.Handle("/api/health/meals/{recordId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPatch:  s.idempotent("health:meals:update", s.handleUpdateMeal),
		http.MethodDelete: s.handleDeleteMeal,
	}))
	apiMux.Handle("/api/health/workouts", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListWorkouts,
		http.MethodPost: s.idempotent("health:workouts:create", s.handleCreateWorkout),
	}))
	apiMux.Handle("/api/health/workouts/{recordId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPatch:  s.idempotent("health:workouts:update", s.handleUpdateWorkout),
		http.MethodDelete: s.handleDeleteWorkout,
	}))
	apiMux.Handle("/api/health/weights", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListWeights,
		http.MethodPost: s.idempotent("health:weights:create", s.handleCreateWeight),
	}))
	apiMux.Handle("/api/health/weights/{recordId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPatch:  s.idempotent("health:weights:update", s.handleUpdateWeight),
		http.MethodDelete: s.handleDeleteWeight,
	}))
	apiMux.Handle("/api/health/goal", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetHealthGoal,
		http.MethodPut: s.idempotent("health:goal", s.handlePutHealthGoal),
	}))
	apiMux.Handle("/api/modules", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleListModules,
	}))
	apiMux.Handle("/api/modules/{module}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPatch: s.idempotent("modules:update", s.handleUpdateModule),
	}))

	apiMux.Handle("/api/mcp/credentials", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListMcpCredentials,
		http.MethodPost: s.idempotent("mcp:credentials:create", s.handleCreateMcpCredential),
	}))
	apiMux.Handle("/api/mcp/credentials/{credentialId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodDelete: s.handleRevokeMcpCredential,
	}))

	apiMux.Handle("/api/backups", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet:  s.handleListBackups,
		http.MethodPost: s.idempotent("backups:create", s.handleCreateBackup),
	}))
	apiMux.Handle("/api/backups/config", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetBackupConfig,
		http.MethodPut: s.idempotent("backups:config", s.handlePutBackupConfig),
	}))
	apiMux.Handle("/api/backups/upload-restore", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.idempotent("backups:upload-restore", s.handleUploadRestore),
	}))
	apiMux.Handle("/api/backups/{backupId}/download", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleDownloadBackup,
	}))
	apiMux.Handle("/api/backups/{backupId}/restore", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodPost: s.idempotent("backups:restore", s.handleRestoreBackup),
	}))
	apiMux.Handle("/api/jobs", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleListJobs,
	}))
	apiMux.Handle("/api/jobs/{jobId}", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleGetJob,
	}))
	apiMux.Handle("/api/export", s.dispatch(versionRequired, map[string]handlerFunc{
		http.MethodGet: s.handleExport,
	}))

	// /api/ 下未匹配的路径统一走 JSON 404，避免 ServeMux 默认纯文本响应。
	apiMux.HandleFunc("/", s.handleRootNotFound)

	root := http.NewServeMux()
	root.Handle("/api/", s.recoverer(s.requestLogger(s.withRateLimit(s.withRestoreGuard(apiMux)))))
	root.Handle("/openapi.yaml", s.only(http.MethodGet, http.HandlerFunc(s.handleOpenAPI)))
	root.Handle("/docs", s.only(http.MethodGet, http.HandlerFunc(s.handleDocs)))
	root.HandleFunc("/", s.handleRootNotFound)
	return root
}

func (s *Server) now() time.Time {
	return time.Now().UTC()
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

func (s *Server) internal(err error) *apiError {
	s.logger.Error("request failed", "err", err)
	return &apiError{status: http.StatusInternalServerError, code: CodeInternal, message: "internal server error"}
}
