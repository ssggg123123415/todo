package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"todo/windows/internal/authguard"
	"todo/windows/internal/capture"
	"todo/windows/internal/config"
	"todo/windows/internal/connection"
	"todo/windows/internal/credentials"
	"todo/windows/internal/localdb"
)

const (
	wrongPassword   = "wrong-password"
	correctPassword = "correct-password"
)

// loginServer 统计 /auth/login 实际请求数，便于断言后台不会重复消耗服务端失败次数。
func loginServer(t *testing.T, logins *atomic.Int32, status int, accept, items string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/healthz":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case "/api/bootstrap":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state": "verified", "timezone": "Asia/Shanghai", "serverTime": "2026-12-17T23:40:00Z",
			})
		case "/api/auth/login":
			logins.Add(1)
			var payload struct {
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if accept != "" {
				if payload.Password == accept {
					_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
					return
				}
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
				return
			}
			if status == http.StatusOK {
				_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
				return
			}
			w.WriteHeader(status)
			if status == http.StatusLocked {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": "ACCOUNT_LOCKED", "message": "too many failed login attempts, try again in 15 minutes",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
		case "/api/modules":
			_, _ = w.Write([]byte(items))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func newAuthTestApp(t *testing.T, serverURL string) *App {
	t.Helper()
	app := newAuthTestAppInDir(t, t.TempDir())
	if err := app.SaveConnection(serverURL, testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	return app
}

// newAuthTestAppInDir 在指定数据目录构造 App；复用同一目录可模拟客户端退出后重启。
func newAuthTestAppInDir(t *testing.T, dir string) *App {
	t.Helper()
	settings, err := config.Open(dir)
	if err != nil {
		t.Fatalf("config.Open() error = %v", err)
	}
	database, err := localdb.Open(filepath.Join(dir, "local.db"))
	if err != nil {
		t.Fatalf("localdb.Open() error = %v", err)
	}
	app := &App{
		dataDir:  dir,
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		settings: settings,
		db:       database,
		conn:     connection.New(),
	}
	t.Cleanup(func() { closeAuthTestApp(app) })
	return app
}

func closeAuthTestApp(app *App) {
	if app.db != nil {
		_ = app.db.Close()
		app.db = nil
	}
}

func moduleReason(t *testing.T, result any) string {
	t.Helper()
	payload, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	reason, _ := payload["reason"].(string)
	return reason
}

func TestModulesAuthenticatesOnlyOnceUnderWrongPassword(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusUnauthorized, "", "")
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	first, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, first); reason != connection.CodeInvalidPassword {
		t.Fatalf("first reason = %q, want invalid_password", reason)
	}

	second, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, second); reason != connection.CodeInvalidPassword {
		t.Fatalf("second reason = %q, want invalid_password", reason)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 (background must stop after credential error)", hits)
	}
}

func TestModulesReportsAccountLockedWithoutNewRequest(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusLocked, "", "")
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	if _, err := app.Modules(ctx); err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeAccountLocked {
		t.Fatalf("reason = %q, want account_locked", reason)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 during lock window", hits)
	}
}

func TestCaptureParseFallsBackToLocalAfterCredentialError(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusUnauthorized, "", "")
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		result, err := app.CaptureParse(ctx, "明天 19:00 交作业")
		if err != nil {
			t.Fatalf("CaptureParse() error = %v, want local fallback", err)
		}
		preview, ok := result.(capture.Result)
		if !ok {
			t.Fatalf("unexpected preview type %T", result)
		}
		if preview.Source != "local" {
			t.Fatalf("preview.Source = %q, want local", preview.Source)
		}
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 (capture parse must not re-authenticate)", hits)
	}
}

func TestSaveConnectionWithNewPasswordResumesBackgroundAuth(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusOK, correctPassword,
		`{"items":[{"module":"tasks","enabled":true,"updatedAt":"2026-12-17T00:00:00Z"}]}`)
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeInvalidPassword {
		t.Fatalf("reason = %q, want invalid_password", reason)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	// 更新凭据是卡里允许的恢复入口。
	if err := app.SaveConnection(server.URL+"/api", correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	result, err = app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["available"] != true {
		t.Fatalf("unexpected result after credential update: %+v", payload)
	}
	if hits := logins.Load(); hits != 2 {
		t.Fatalf("login requests = %d, want 2 (one attempt after credential update)", hits)
	}
}

func TestRetryFailedClearsAuthPauseForExplicitRetry(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusUnauthorized, "", "")
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	if _, err := app.Modules(ctx); err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	if _, running, err := app.RetryFailed(ctx); err != nil || running {
		t.Fatalf("RetryFailed() = running %v, err %v", running, err)
	}
	if _, err := app.Modules(ctx); err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if hits := logins.Load(); hits != 2 {
		t.Fatalf("login requests = %d, want 2 after explicit retry", hits)
	}
}

func TestTestConnectionShowsLockRetryTimeWithoutRepeatedRequests(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusLocked, "", "")
	app := newAuthTestApp(t, server.URL+"/api")
	ctx := context.Background()

	_, err := app.TestConnection(ctx, server.URL+"/api", "")
	connErr := connection.AsError(err)
	if connErr.Code != connection.CodeAccountLocked {
		t.Fatalf("TestConnection() error = %v, want account_locked", err)
	}
	if connErr.RetryAfterSeconds < 890 {
		t.Fatalf("retryAfterSeconds = %d, want about 900", connErr.RetryAfterSeconds)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	_, err = app.TestConnection(ctx, server.URL+"/api", "")
	connErr = connection.AsError(err)
	if connErr.Code != connection.CodeAccountLocked || connErr.RetryAfterSeconds <= 0 {
		t.Fatalf("second TestConnection() = %+v, want account_locked with retry time", connErr)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 (paused test must not hit the server)", hits)
	}

	// 用户手动输入其他密码属于明确的新尝试，不受已保存凭据的暂停影响。
	if _, err := app.TestConnection(ctx, server.URL+"/api", "another-password"); err == nil {
		t.Fatalf("TestConnection() with typed password should reach the server and fail")
	}
	if hits := logins.Load(); hits != 2 {
		t.Fatalf("login requests = %d, want 2 after manual attempt", hits)
	}
}

// TestWrongCredentialStaysPausedAfterRestart 覆盖“错误凭据首次失败 → 退出 → 重启 → 不再登录”。
func TestWrongCredentialStaysPausedAfterRestart(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusUnauthorized, "", "")
	dir := t.TempDir()
	ctx := context.Background()

	app := newAuthTestAppInDir(t, dir)
	if err := app.SaveConnection(server.URL+"/api", wrongPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeInvalidPassword {
		t.Fatalf("reason = %q, want invalid_password", reason)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}
	closeAuthTestApp(app)

	// 同一数据目录重启后沿用暂停，普通同步唤醒也不得重新登录。
	restarted := newAuthTestAppInDir(t, dir)
	restarted.wakeSync()
	result, err = restarted.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() after restart error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeInvalidPassword {
		t.Fatalf("reason after restart = %q, want invalid_password", reason)
	}
	if pause := restarted.authPause(server.URL+"/api", "restart.check"); pause == nil || pause.Code != authguard.CodeInvalidPassword {
		t.Fatalf("auth pause after restart = %+v, want invalid_password", pause)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 after restart", hits)
	}
}

// TestAccountLockedKeepsRetryTimeAfterRestart 覆盖“锁定期间重启 → 沿用解除时间、不登录”。
func TestAccountLockedKeepsRetryTimeAfterRestart(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusLocked, "", "")
	dir := t.TempDir()
	ctx := context.Background()

	app := newAuthTestAppInDir(t, dir)
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeAccountLocked {
		t.Fatalf("reason = %q, want account_locked", reason)
	}
	original := app.authPause(server.URL+"/api", "first.check")
	if original == nil || original.Until.IsZero() {
		t.Fatalf("pause = %+v, want account_locked with retry time", original)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}
	closeAuthTestApp(app)

	restarted := newAuthTestAppInDir(t, dir)
	result, err = restarted.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() after restart error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeAccountLocked {
		t.Fatalf("reason after restart = %q, want account_locked", reason)
	}
	pause := restarted.authPause(server.URL+"/api", "restart.check")
	if pause == nil || !pause.Until.Equal(original.Until) {
		t.Fatalf("pause after restart = %+v, want original retry time %v", pause, original.Until)
	}
	if pause.RetryAfter(time.Now()) <= 0 {
		t.Fatalf("retryAfterSeconds = %d, want a running countdown", pause.RetryAfter(time.Now()))
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 during lock window", hits)
	}
}

// TestExpiredLockRetriesAfterRestart 覆盖“解除时间已过 → 正常尝试”。
func TestExpiredLockRetriesAfterRestart(t *testing.T) {
	var logins atomic.Int32
	items := `{"items":[{"module":"tasks","enabled":true,"updatedAt":"2026-12-17T00:00:00Z"}]}`
	server := loginServer(t, &logins, http.StatusOK, correctPassword, items)
	dir := t.TempDir()
	ctx := context.Background()

	app := newAuthTestAppInDir(t, dir)
	if err := app.SaveConnection(server.URL+"/api", correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	closeAuthTestApp(app)

	// 模拟上一次运行在锁定期间退出：解除时间已过。
	now := time.Now()
	store := authguard.NewFileStore(filepath.Join(dir, authPauseFileName))
	if err := store.Save(authguard.Record{
		ServerURL:         server.URL + "/api",
		CredentialVersion: credentials.Version(dir),
		Code:              authguard.CodeAccountLocked,
		Message:           "连续登录失败次数过多，请稍后再试",
		Source:            "sync.login",
		Since:             now.Add(-20 * time.Minute),
		Until:             now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("Save() pause record error = %v", err)
	}

	restarted := newAuthTestAppInDir(t, dir)
	result, err := restarted.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["available"] != true {
		t.Fatalf("result = %+v, want modules available after lock expiry", result)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 after lock expiry", hits)
	}
	if record, err := store.Load(); err != nil || record.Code != "" {
		t.Fatalf("expired pause record should be cleared, got %+v (err %v)", record, err)
	}
}

// TestRetryFailedKeepsAccountLockAfterRestart 防止重启后手动重试提前清掉锁定倒计时。
func TestRetryFailedKeepsAccountLockAfterRestart(t *testing.T) {
	var logins atomic.Int32
	server := loginServer(t, &logins, http.StatusLocked, "", "")
	dir := t.TempDir()
	ctx := context.Background()

	app := newAuthTestAppInDir(t, dir)
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	if _, err := app.Modules(ctx); err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	closeAuthTestApp(app)

	restarted := newAuthTestAppInDir(t, dir)
	if _, _, err := restarted.RetryFailed(ctx); err != nil {
		t.Fatalf("RetryFailed() error = %v", err)
	}
	if pause := restarted.authPause(server.URL+"/api", "retry.check"); pause == nil || pause.Code != authguard.CodeAccountLocked {
		t.Fatalf("pause after retry = %+v, want account_locked kept", pause)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 during lock window", hits)
	}
}

// TestCredentialUpdateClearsPauseAfterRestart 覆盖“换凭据清除暂停”。
func TestCredentialUpdateClearsPauseAfterRestart(t *testing.T) {
	var logins atomic.Int32
	items := `{"items":[{"module":"tasks","enabled":true,"updatedAt":"2026-12-17T00:00:00Z"}]}`
	server := loginServer(t, &logins, http.StatusOK, correctPassword, items)
	dir := t.TempDir()
	ctx := context.Background()

	app := newAuthTestAppInDir(t, dir)
	if err := app.SaveConnection(server.URL+"/api", wrongPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	if _, err := app.Modules(ctx); err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if hits := logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}
	closeAuthTestApp(app)

	restarted := newAuthTestAppInDir(t, dir)
	if err := restarted.SaveConnection(server.URL+"/api", correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	result, err := restarted.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["available"] != true {
		t.Fatalf("result = %+v, want modules available after credential update", result)
	}
	if hits := logins.Load(); hits != 2 {
		t.Fatalf("login requests = %d, want 2 (one attempt after credential update)", hits)
	}
}

// firstRunServer 模拟首启：/api/bootstrap 初始返回 uninitialized，/api/setup 成功后切到 unverified。
// 未初始化期间 /api/auth/login 与服务端一致地返回 401，但不产生暂停。
type firstRunServer struct {
	logins atomic.Int32
	state  atomic.Value // string
	accept string
	server *httptest.Server
}

func newFirstRunServer(t *testing.T, accept string) *firstRunServer {
	t.Helper()
	fake := &firstRunServer{accept: accept}
	fake.state.Store("uninitialized")
	fake.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/healthz":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case "/api/bootstrap":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": fake.state.Load().(string)})
		case "/api/setup":
			// 与真实服务端一致：先写状态码再写响应体。
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok", "createdAt": "2026-12-18T00:00:00Z"})
		case "/api/auth/login":
			fake.logins.Add(1)
			if fake.state.Load().(string) == "uninitialized" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
				return
			}
			var payload struct {
				Password string `json:"password"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload.Password != fake.accept {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{"module": "tasks", "enabled": true, "updatedAt": "2026-12-18T00:00:00Z"}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fake.server.Close)
	return fake
}

func (f *firstRunServer) setState(state string) { f.state.Store(state) }

// baseURL 返回服务基址；服务地址按部署约定包含 /api。
func (f *firstRunServer) baseURL() string { return f.server.URL + "/api" }

// TestUninitializedConnectionDoesNotRecordPause 覆盖 GAP-06 路径一与“错误码不污染暂停记录”：
// 首启未初始化时保存连接并触发后台登录，错误码为 server_uninitialized，且不写任何暂停记录。
func TestUninitializedConnectionDoesNotRecordPause(t *testing.T) {
	server := newFirstRunServer(t, correctPassword)
	dir := t.TempDir()
	app := newAuthTestAppInDir(t, dir)
	ctx := context.Background()

	if err := app.SaveConnection(server.baseURL(), correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}

	// 连接测试与模块列表都不得把未初始化当成密码错误。
	if _, err := app.TestConnection(ctx, server.baseURL(), ""); err == nil {
		t.Fatalf("TestConnection() should report server_uninitialized")
	} else if code := connection.AsError(err).Code; code != connection.CodeUninitialized {
		t.Fatalf("TestConnection() code = %q, want server_uninitialized", code)
	}
	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeUninitialized {
		t.Fatalf("Modules() reason = %q, want server_uninitialized", reason)
	}
	// 捕获同样不把未初始化当成凭据错误：回落本地草稿，仍不写暂停记录。
	preview, err := app.CaptureParse(ctx, "明天 19:00 交作业")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v, want local fallback", err)
	}
	if parsed, ok := preview.(capture.Result); !ok || parsed.Source != "local" {
		t.Fatalf("preview = %+v, want local fallback for uninitialized server", preview)
	}
	if pause := app.authPause(server.baseURL(), "test.check"); pause != nil {
		t.Fatalf("uninitialized server must not register a pause, got %+v", pause)
	}
	if _, statErr := os.Stat(filepath.Join(dir, authPauseFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("auth-pause.json must not be written for uninitialized server (err %v)", statErr)
	}
}

// TestSetupCompletionClearsPauseAutomatically 覆盖 GAP-06 的自动恢复：
// 初始化完成后由 /api/setup 成功回调解除误登记暂停，无需手动重试即可继续认证。
func TestSetupCompletionClearsPauseAutomatically(t *testing.T) {
	server := newFirstRunServer(t, correctPassword)
	dir := t.TempDir()
	app := newAuthTestAppInDir(t, dir)
	ctx := context.Background()

	if err := app.SaveConnection(server.baseURL(), correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	// 模拟旧版本在未初始化期间遗留的暂停（含持久化记录）。
	app.authGuard().Failed(server.baseURL(), "sync.login", connection.CodeInvalidPassword, "访问密码错误", 0)
	if pause := app.authPause(server.baseURL(), "stale.check"); pause == nil {
		t.Fatalf("precondition: expected a stale invalid_password pause")
	}

	server.setState("unverified")
	app.onServerInitialized()

	if pause := app.authPause(server.baseURL(), "after.setup"); pause != nil {
		t.Fatalf("pause should be cleared once setup completes, got %+v", pause)
	}
	if record, err := authguard.NewFileStore(filepath.Join(dir, authPauseFileName)).Load(); err != nil || record.Code != "" {
		t.Fatalf("persisted pause record should be removed, got %+v (err %v)", record, err)
	}

	// 不需要任何手动重试：下一轮模块读取直接用已保存凭据登录成功。
	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["available"] != true {
		t.Fatalf("result = %+v, want modules available after setup", result)
	}
	if hits := server.logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 (no manual retry required)", hits)
	}
}

// TestSetupCompletionKeepsAccountLockPause 防止“初始化完成”成为放宽暂停的旁路。
func TestSetupCompletionKeepsAccountLockPause(t *testing.T) {
	server := newFirstRunServer(t, correctPassword)
	app := newAuthTestAppInDir(t, t.TempDir())

	if err := app.SaveConnection(server.baseURL(), correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	app.authGuard().Failed(server.baseURL(), "sync.login", connection.CodeAccountLocked, "连续登录失败次数过多，请稍后再试", 60)

	app.onServerInitialized()

	pause := app.authPause(server.baseURL(), "after.setup")
	if pause == nil || pause.Code != connection.CodeAccountLocked {
		t.Fatalf("pause = %+v, want account_locked kept", pause)
	}
}

// TestRealWrongPasswordStillPausesAfterSetup 覆盖 GAP-06 的反向约束：
// 服务端已初始化后真实密码错误仍然登记 invalid_password 暂停，且记录码不被未初始化污染。
func TestRealWrongPasswordStillPausesAfterSetup(t *testing.T) {
	server := newFirstRunServer(t, correctPassword)
	dir := t.TempDir()
	app := newAuthTestAppInDir(t, dir)
	ctx := context.Background()

	if err := app.SaveConnection(server.baseURL(), wrongPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	server.setState("unverified")

	result, err := app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if reason := moduleReason(t, result); reason != connection.CodeInvalidPassword {
		t.Fatalf("reason = %q, want invalid_password after initialization", reason)
	}
	pause := app.authPause(server.baseURL(), "real.wrong")
	if pause == nil || pause.Code != connection.CodeInvalidPassword {
		t.Fatalf("pause = %+v, want invalid_password", pause)
	}
	record, err := authguard.NewFileStore(filepath.Join(dir, authPauseFileName)).Load()
	if err != nil {
		t.Fatalf("Load() pause record error = %v", err)
	}
	if record.Code != connection.CodeInvalidPassword {
		t.Fatalf("pause record code = %q, want invalid_password (never server_uninitialized)", record.Code)
	}
	if hits := server.logins.Load(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	// 保存新凭据仍然是唯一的手动恢复入口之一。
	if err := app.SaveConnection(server.baseURL(), correctPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	result, err = app.Modules(ctx)
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	if payload, ok := result.(map[string]any); !ok || payload["available"] != true {
		t.Fatalf("result = %+v, want modules available after credential update", result)
	}
}
