package connection

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeServerURL(t *testing.T) {
	valid := map[string]string{
		"http://127.0.0.1:8080/":  "http://127.0.0.1:8080",
		"localhost:8080":          "http://localhost:8080",
		"https://example.com/":    "https://example.com",
		"http://[::1]:8080/api/":  "http://[::1]:8080/api",
		"https://example.com/api": "https://example.com/api",
	}
	for raw, want := range valid {
		got, err := NormalizeServerURL(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeServerURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}

	invalid := map[string]string{
		"":                           CodeInvalidURL,
		"http://":                    CodeInvalidURL,
		"ftp://127.0.0.1":            CodeInvalidURL,
		"http://user:pass@127.0.0.1": CodeInvalidURL,
		"http://127.0.0.1:8080?x=1":  CodeInvalidURL,
		"http://example.com":         CodeInsecureURL,
	}
	for raw, code := range invalid {
		_, err := NormalizeServerURL(raw)
		if err == nil {
			t.Fatalf("NormalizeServerURL(%q) expected error", raw)
		}
		if got := AsError(err).Code; got != code {
			t.Fatalf("NormalizeServerURL(%q) code = %q, want %q", raw, got, code)
		}
	}
}

func TestTestConnectionSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/bootstrap":
			if r.Header.Get("X-Api-Version") != "1" {
				w.WriteHeader(http.StatusUpgradeRequired)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"state":      "verified",
				"timezone":   "Asia/Shanghai",
				"serverTime": "2026-11-28T10:00:00Z",
			})
		case "/auth/login":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["password"] != "abcdefghijkl" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "test-token",
				"owner": map[string]string{"timezone": "Asia/Shanghai"},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	result, err := New().Test(context.Background(), server.URL, "abcdefghijkl")
	if err != nil {
		t.Fatalf("Test() error = %v", err)
	}
	if !result.APICompatible || !result.Authenticated {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.State != "verified" || result.Timezone != "Asia/Shanghai" {
		t.Fatalf("unexpected state/timezone: %+v", result)
	}
}

func TestTestConnectionVersionUnsupported(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/bootstrap":
			w.WriteHeader(http.StatusUpgradeRequired)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": "VERSION_UNSUPPORTED", "message": "unsupported",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().Test(context.Background(), server.URL, "abcdefghijkl")
	if err == nil || AsError(err).Code != CodeVersionUnsupport {
		t.Fatalf("Test() error = %v", err)
	}
}

func TestTestConnectionUninitialized(t *testing.T) {
	loginCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/bootstrap":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "uninitialized"})
		case "/auth/login":
			loginCalled = true
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().Test(context.Background(), server.URL, "abcdefghijkl")
	if err == nil || AsError(err).Code != CodeUninitialized {
		t.Fatalf("Test() error = %v", err)
	}
	if loginCalled {
		t.Fatal("login should not be called for uninitialized server")
	}
}

func TestTestConnectionInvalidPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/bootstrap":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "verified", "timezone": "Asia/Shanghai"})
		case "/auth/login":
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "wrong"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().Test(context.Background(), server.URL, "abcdefghijkl")
	if err == nil || AsError(err).Code != CodeInvalidPassword {
		t.Fatalf("Test() error = %v", err)
	}
}

// TestLoginRejectedClassifiesUninitializedServer 覆盖 GAP-06 路径二：
// 服务端未初始化时 /auth/login 也是 401，但必须返回 server_uninitialized，不能当成密码错误。
func TestLoginRejectedClassifiesUninitializedServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/bootstrap":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": "uninitialized"})
		case "/auth/login":
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().Login(context.Background(), server.URL, "abcdefghijkl")
	if err == nil || AsError(err).Code != CodeUninitialized {
		t.Fatalf("Login() error = %v, want server_uninitialized", err)
	}
}

// TestLoginRejectedStaysInvalidPasswordWhenInitialized 保证区分口径不放宽：
// 服务端已初始化（bootstrap=unverified/verified）时，401 仍是 invalid_password。
func TestLoginRejectedStaysInvalidPasswordWhenInitialized(t *testing.T) {
	for _, state := range []string{"unverified", "verified"} {
		t.Run(state, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/bootstrap":
					_ = json.NewEncoder(w).Encode(map[string]any{"state": state})
				case "/auth/login":
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()

			_, err := New().Login(context.Background(), server.URL, "abcdefghijkl")
			if err == nil || AsError(err).Code != CodeInvalidPassword {
				t.Fatalf("Login() error = %v, want invalid_password", err)
			}
		})
	}
}

// TestTestConnectionReclassifiesRejectedLoginAsUninitialized 覆盖首启竞态：
// 读取 /bootstrap 时仍有 owner，登录前 owner 被清空，401 需按未初始化处理。
func TestTestConnectionReclassifiesRejectedLoginAsUninitialized(t *testing.T) {
	var bootstrapCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/bootstrap":
			bootstrapCalls++
			state := "verified"
			if bootstrapCalls > 1 {
				state = "uninitialized"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"state": state})
		case "/auth/login":
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED", "message": "unauthorized"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().Test(context.Background(), server.URL, "abcdefghijkl")
	if err == nil || AsError(err).Code != CodeUninitialized {
		t.Fatalf("Test() error = %v, want server_uninitialized", err)
	}
}

func TestTestConnectionPasswordLength(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer server.Close()

	_, err := New().Test(context.Background(), server.URL, "short")
	if err == nil || AsError(err).Code != CodeInvalidPassword {
		t.Fatalf("Test() error = %v", err)
	}
	if called {
		t.Fatal("server should not be called when password length is invalid")
	}

	cases := []struct {
		name     string
		password string
		wantErr  bool
	}{
		{name: "empty", password: "", wantErr: true},
		{name: "six ascii", password: "abcdef", wantErr: true},
		{name: "seven ascii", password: "abcdefg"},
		{name: "128 ascii", password: strings.Repeat("a", 128)},
		{name: "129 ascii", password: strings.Repeat("a", 129), wantErr: true},
		{name: "six cjk", password: strings.Repeat("密", 6), wantErr: true},
		{name: "seven cjk", password: strings.Repeat("密", 7)},
		{name: "128 cjk", password: strings.Repeat("密", 128)},
		{name: "129 cjk", password: strings.Repeat("密", 129), wantErr: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := ValidatePassword(testCase.password)
			if testCase.wantErr {
				if err == nil || AsError(err).Code != CodeInvalidPassword {
					t.Fatalf("ValidatePassword() error = %v, want invalid_password", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidatePassword() unexpected error = %v", err)
			}
		})
	}

	// 上界越界同样不应发起网络请求。
	if _, err := New().Test(context.Background(), server.URL, strings.Repeat("a", 129)); err == nil || AsError(err).Code != CodeInvalidPassword {
		t.Fatalf("Test() with 129 characters error = %v", err)
	}
}

func TestParseCaptureSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "test-token",
				"owner": map[string]string{"timezone": "Asia/Shanghai"},
			})
		case "/api/capture/parse":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Header.Get("X-Api-Version") != "1" {
				w.WriteHeader(http.StatusUpgradeRequired)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw":           "明天 19:00 交作业 !高",
				"module":        "tasks",
				"fields":        map[string]any{"title": "交作业", "dueDate": "2026-11-29", "dueTime": "19:00", "priority": "high", "projectName": nil},
				"missing":       []string{},
				"ambiguous":     []any{},
				"moduleEnabled": true,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	result, err := New().ParseCapture(context.Background(), server.URL+"/api", "abcdefghijkl", "明天 19:00 交作业 !高")
	if err != nil {
		t.Fatalf("ParseCapture() error = %v", err)
	}
	if result.Module != "tasks" || !result.ModuleEnabled {
		t.Fatalf("unexpected result: %+v", result)
	}
	var fields struct {
		Title    string  `json:"title"`
		DueDate  *string `json:"dueDate"`
		Priority *string `json:"priority"`
	}
	if err := json.Unmarshal(result.Fields, &fields); err != nil {
		t.Fatalf("decode fields error = %v", err)
	}
	if fields.Title != "交作业" || fields.DueDate == nil || *fields.DueDate != "2026-11-29" || fields.Priority == nil || *fields.Priority != "high" {
		t.Fatalf("unexpected fields: %+v", fields)
	}
}

func TestParseCaptureInvalidPassword(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/auth/login" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "UNAUTHORIZED"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	_, err := New().ParseCapture(context.Background(), server.URL, "abcdefghijkl", "买牛奶")
	if err == nil || AsError(err).Code != CodeInvalidPassword {
		t.Fatalf("ParseCapture() error = %v", err)
	}
}

func TestParseCaptureUnreachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := New().ParseCapture(context.Background(), url, "abcdefghijkl", "买牛奶")
	if err == nil || AsError(err).Code != CodeUnreachable {
		t.Fatalf("ParseCapture() error = %v", err)
	}
}

func TestAsError(t *testing.T) {
	base := errors.New("boom")
	got := AsError(&Error{Code: CodeUnreachable, Message: "no", Err: base})
	if got.Code != CodeUnreachable || !errors.Is(got, base) {
		t.Fatalf("AsError() = %+v", got)
	}
	if fallback := AsError(base); fallback.Code != CodeUnexpected {
		t.Fatalf("AsError() fallback = %+v", fallback)
	}
}

func TestListModulesSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules":
			if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-Api-Version") != "1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"module": "tasks", "enabled": true, "updatedAt": "2026-11-28T00:00:00Z"},
				{"module": "finance", "enabled": false, "updatedAt": "2026-11-28T00:00:00Z"},
				{"module": "health", "enabled": true, "updatedAt": "2026-11-28T00:00:00Z"},
			}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	items, err := New().ListModules(context.Background(), server.URL+"/api", "abcdefghijkl")
	if err != nil {
		t.Fatalf("ListModules() error = %v", err)
	}
	if len(items) != 3 || items[1].Module != "finance" || items[1].Enabled {
		t.Fatalf("unexpected modules: %+v", items)
	}
}

func TestUpdateModulePatchesEnabled(t *testing.T) {
	var method, enabled string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules/tasks":
			method = r.Method
			var body map[string]bool
			_ = json.NewDecoder(r.Body).Decode(&body)
			enabled = map[bool]string{true: "on", false: "off"}[body["enabled"]]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"module": "tasks", "enabled": false, "updatedAt": "2026-11-28T00:00:00Z",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	setting, err := New().UpdateModule(context.Background(), server.URL+"/api", "abcdefghijkl", "tasks", false)
	if err != nil {
		t.Fatalf("UpdateModule() error = %v", err)
	}
	if method != http.MethodPatch || enabled != "off" {
		t.Fatalf("unexpected request: method=%s enabled=%s", method, enabled)
	}
	if setting.Module != "tasks" || setting.Enabled {
		t.Fatalf("unexpected setting: %+v", setting)
	}
}

func TestUpdateModuleConflict(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules/finance":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "RESTORE_IN_PROGRESS", "message": "restore in progress"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	_, err := New().UpdateModule(context.Background(), server.URL+"/api", "abcdefghijkl", "finance", false)
	connErr := AsError(err)
	if err == nil || connErr.Code != CodeRestoreInProgress || connErr.Message != "restore in progress" {
		t.Fatalf("UpdateModule() error = %+v", connErr)
	}
}
