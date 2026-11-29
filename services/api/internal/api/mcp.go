package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"todo/api/internal/auth"
	"todo/api/internal/store"
)

const mcpRatePerMinute = 60

// mcpPermission 描述一个端点在 D-5 矩阵中的归属；未列出的端点不对 MCP 开放。
type mcpPermission struct {
	module string
	action string
}

// mcpPermissions 与 D-5 §三一致：读取 15、新增 7、修改 9，共 31 个操作。
var mcpPermissions = map[string]mcpPermission{
	"GET /api/workspaces":                   {"tasks", "read"},
	"POST /api/workspaces":                  {"tasks", "create"},
	"GET /api/workspaces/{workspaceId}":     {"tasks", "read"},
	"PATCH /api/workspaces/{workspaceId}":   {"tasks", "update"},
	"GET /api/projects":                     {"tasks", "read"},
	"POST /api/projects":                    {"tasks", "create"},
	"GET /api/projects/{projectId}":         {"tasks", "read"},
	"PATCH /api/projects/{projectId}":       {"tasks", "update"},
	"GET /api/tasks":                        {"tasks", "read"},
	"POST /api/tasks":                       {"tasks", "create"},
	"GET /api/tasks/{taskId}":               {"tasks", "read"},
	"PATCH /api/tasks/{taskId}":             {"tasks", "update"},
	"POST /api/tasks/{taskId}/complete":     {"tasks", "update"},
	"POST /api/tasks/{taskId}/reopen":       {"tasks", "update"},
	"GET /api/ledger":                       {"finance", "read"},
	"POST /api/ledger":                      {"finance", "create"},
	"GET /api/ledger/{entryId}":             {"finance", "read"},
	"PATCH /api/ledger/{entryId}":           {"finance", "update"},
	"GET /api/finance/config":               {"finance", "read"},
	"GET /api/finance/budget":               {"finance", "read"},
	"GET /api/finance/summary":              {"finance", "read"},
	"GET /api/health/meals":                 {"health", "read"},
	"POST /api/health/meals":                {"health", "create"},
	"PATCH /api/health/meals/{recordId}":    {"health", "update"},
	"GET /api/health/workouts":              {"health", "read"},
	"POST /api/health/workouts":             {"health", "create"},
	"PATCH /api/health/workouts/{recordId}": {"health", "update"},
	"GET /api/health/weights":               {"health", "read"},
	"POST /api/health/weights":              {"health", "create"},
	"PATCH /api/health/weights/{recordId}":  {"health", "update"},
	"GET /api/health/goal":                  {"health", "read"},
}

type principal struct {
	session *store.Session
	mcp     *store.McpCredential
}

type principalKey struct{}

func principalFrom(ctx context.Context) (*principal, bool) {
	value, ok := ctx.Value(principalKey{}).(*principal)
	if !ok || value == nil {
		return nil, false
	}
	return value, true
}

// authenticateRequest 在 dispatch 内按 D-5 顺序校验令牌：会话优先，其次 MCP 凭据。
// 仅 versionRequired 的端点调用；公开端点（healthz/bootstrap/setup/login）不经过这里。
func (s *Server) authenticateRequest(r *http.Request) (*principal, *apiError) {
	token, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		return nil, unauthorized()
	}
	tokenHash := auth.HashToken(token)

	session, err := s.store.SessionByTokenHash(r.Context(), tokenHash)
	if err == nil {
		if err := s.store.TouchSession(r.Context(), session.ID, s.now()); err != nil {
			s.logger.Warn("touch session failed", "err", err)
		}
		return &principal{session: &session}, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, s.internal(err)
	}

	credential, err := s.store.McpCredentialByTokenHash(r.Context(), tokenHash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, unauthorized()
	}
	if err != nil {
		return nil, s.internal(err)
	}
	if credential.RevokedAt != nil {
		return nil, credentialRevoked()
	}
	if !s.credentialLimiter.allow(credential.ID, time.Now()) {
		return nil, rateLimited()
	}

	permission, ok := mcpPermissions[r.Method+" "+r.Pattern]
	if !ok {
		return nil, forbiddenReason("action")
	}
	if !containsString(credential.Modules, permission.module) {
		return nil, forbiddenReason("module_scope")
	}
	if !containsString(credential.Actions, permission.action) {
		return nil, forbiddenReason("action")
	}
	if permission.action != "read" && strings.TrimSpace(r.Header.Get("Idempotency-Key")) == "" {
		return nil, validationError("Idempotency-Key", "Idempotency-Key header is required for MCP write operations")
	}
	return &principal{mcp: &credential}, nil
}

// withAuthentication 只对需要认证的端点启用 MCP/会话判定，并把握主体放入上下文。
func (s *Server) withAuthentication(policy versionPolicy, next http.Handler) http.Handler {
	if policy != versionRequired {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subject, apiErr := s.authenticateRequest(r)
		if apiErr != nil {
			writeError(w, s.logger, apiErr)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, subject)))
	})
}

// writeSource 返回本次写入的 source 与凭据快照；web/同步路径返回空凭据，写库时显式清空列。
func (s *Server) writeSource(r *http.Request) (string, *string, *string) {
	if subject, ok := principalFrom(r.Context()); ok && subject.mcp != nil {
		id := subject.mcp.ID
		name := subject.mcp.Name
		return "mcp", &id, &name
	}
	return "web", nil, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

type credentialLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateLimiter
}

func newCredentialLimiter() *credentialLimiter {
	return &credentialLimiter{buckets: make(map[string]*rateLimiter)}
}

func (l *credentialLimiter) allow(id string, now time.Time) bool {
	l.mu.Lock()
	bucket, ok := l.buckets[id]
	if !ok {
		bucket = newRateLimiter(mcpRatePerMinute)
		l.buckets[id] = bucket
	}
	l.mu.Unlock()
	return bucket.allow(now)
}

type credentialCreateRequest struct {
	Name    string   `json:"name"`
	Modules []string `json:"modules"`
	Actions []string `json:"actions"`
}

type credentialCreateResponse struct {
	Credential store.McpCredential `json:"credential"`
	Token      string              `json:"token"`
}

func (s *Server) handleListMcpCredentials(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	items, err := s.store.ListMcpCredentials(r.Context())
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Server) handleCreateMcpCredential(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	var request credentialCreateRequest
	if apiErr := decodeJSON(w, r, &request, s.cfg.MaxBodyBytes); apiErr != nil {
		return apiErr
	}

	name := strings.TrimSpace(request.Name)
	if length := utf8.RuneCountInString(name); length < 1 || length > 50 {
		return validationError("name", "name must be 1-50 characters")
	}
	modules, apiErr := normalizeCredentialValues(request.Modules, "modules",
		[]string{"tasks", "finance", "health"})
	if apiErr != nil {
		return apiErr
	}
	actions, apiErr := normalizeCredentialValues(request.Actions, "actions",
		[]string{"read", "create", "update"})
	if apiErr != nil {
		return apiErr
	}

	token, tokenHash, err := auth.NewToken()
	if err != nil {
		return s.internal(err)
	}
	credential, err := s.store.CreateMcpCredential(r.Context(), name, modules, actions, tokenHash, s.now())
	if errors.Is(err, store.ErrCredentialLimit) {
		return credentialLimitReached()
	}
	if errors.Is(err, store.ErrDuplicateName) {
		return validationError("name", "an active credential with this name already exists")
	}
	if err != nil {
		return s.internal(err)
	}
	writeJSON(w, s.logger, http.StatusCreated, credentialCreateResponse{
		Credential: credential,
		Token:      token,
	})
	return nil
}

func (s *Server) handleRevokeMcpCredential(w http.ResponseWriter, r *http.Request) error {
	if _, apiErr := s.authenticate(r); apiErr != nil {
		return apiErr
	}
	err := s.store.RevokeMcpCredential(r.Context(), r.PathValue("credentialId"), s.now())
	if errors.Is(err, store.ErrNotFound) {
		return notFound()
	}
	if err != nil {
		return s.internal(err)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func normalizeCredentialValues(raw []string, field string, allowed []string) ([]string, *apiError) {
	if len(raw) == 0 {
		return nil, validationError(field, field+" must contain at least one item")
	}
	seen := make(map[string]struct{}, len(raw))
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		if !containsString(allowed, value) {
			return nil, validationError(field, field+" contains an unsupported value")
		}
		if _, ok := seen[value]; ok {
			return nil, validationError(field, field+" must not contain duplicates")
		}
		seen[value] = struct{}{}
		values = append(values, value)
	}
	return values, nil
}
