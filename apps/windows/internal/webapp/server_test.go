package webapp

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func assetName(t *testing.T, h http.Handler, ext string) string {
	t.Helper()
	impl, ok := h.(*handler)
	if !ok {
		t.Fatalf("unexpected handler type %T", h)
	}
	entries, err := fs.ReadDir(impl.assets, "assets")
	if err != nil {
		t.Fatalf("ReadDir(assets) error = %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ext) {
			return entry.Name()
		}
	}
	t.Fatalf("no %s asset found", ext)
	return ""
}

func TestHandlerRoutesAndSecurity(t *testing.T) {
	handler, base, err := NewHandler("/app")
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	if base != "/app" {
		t.Fatalf("base = %q", base)
	}
	jsAsset := assetName(t, handler, ".js")
	cssAsset := assetName(t, handler, ".css")

	cases := []struct {
		name        string
		method      string
		path        string
		wantStatus  int
		wantType    string
		bodyContain string
		location    string
	}{
		{name: "root redirect", method: http.MethodGet, path: "/", wantStatus: http.StatusFound, location: "/app/"},
		{name: "base redirect", method: http.MethodGet, path: "/app", wantStatus: http.StatusFound, location: "/app/"},
		{name: "index", method: http.MethodGet, path: "/app/", wantStatus: http.StatusOK, wantType: "text/html", bodyContain: "<!doctype html>"},
		{name: "history route", method: http.MethodGet, path: "/app/today", wantStatus: http.StatusOK, wantType: "text/html", bodyContain: "<!doctype html>"},
		{name: "settings route", method: http.MethodGet, path: "/app/settings", wantStatus: http.StatusOK, wantType: "text/html"},
		{name: "asset", method: http.MethodGet, path: "/app/assets/" + jsAsset, wantStatus: http.StatusOK, wantType: "javascript"},
		{name: "css", method: http.MethodGet, path: "/app/assets/" + cssAsset, wantStatus: http.StatusOK, wantType: "text/css"},
		{name: "missing asset", method: http.MethodGet, path: "/app/assets/missing.js", wantStatus: http.StatusNotFound},
		{name: "outside base", method: http.MethodGet, path: "/other", wantStatus: http.StatusNotFound},
		{name: "traversal", method: http.MethodGet, path: "/app/../secret", wantStatus: http.StatusNotFound},
		{name: "method", method: http.MethodPost, path: "/app/today", wantStatus: http.StatusMethodNotAllowed},
		{name: "head", method: http.MethodHead, path: "/app/today", wantStatus: http.StatusOK, wantType: "text/html"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			req := httptest.NewRequest(testCase.method, testCase.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != testCase.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, testCase.wantStatus)
			}
			if testCase.location != "" && rec.Header().Get("Location") != testCase.location {
				t.Fatalf("Location = %q, want %q", rec.Header().Get("Location"), testCase.location)
			}
			if testCase.wantType != "" && !strings.Contains(rec.Header().Get("Content-Type"), testCase.wantType) {
				t.Fatalf("Content-Type = %q, want contains %q", rec.Header().Get("Content-Type"), testCase.wantType)
			}
			if testCase.bodyContain != "" && !strings.Contains(rec.Body.String(), testCase.bodyContain) {
				t.Fatalf("body missing %q", testCase.bodyContain)
			}
			if testCase.method == http.MethodHead && rec.Body.Len() != 0 {
				t.Fatalf("HEAD returned body: %q", rec.Body.String())
			}
			if testCase.wantStatus == http.StatusOK {
				if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
					t.Fatalf("missing CSP: %q", csp)
				}
				if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
					t.Fatal("missing nosniff header")
				}
			}
		})
	}
}

func TestCustomBasePath(t *testing.T) {
	handler, base, err := NewHandler("/todo/")
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	if base != "/todo" {
		t.Fatalf("base = %q", base)
	}
	jsAsset := assetName(t, handler, ".js")

	for _, path := range []string{"/todo/", "/todo/today", "/todo/assets/" + jsAsset} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
	}
}

func TestInvalidBasePath(t *testing.T) {
	if _, _, err := NewHandler("/"); err == nil {
		t.Fatal("NewHandler(/) expected error")
	}
	if _, _, err := NewHandler("/app/../x"); err == nil {
		t.Fatal("NewHandler(traversal) expected error")
	}
}

func TestAPIProxyForwardsToConfiguredServer(t *testing.T) {
	var gotPath, gotQuery, gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	handler, _, err := NewHandler("/app", func() string { return upstream.URL + "/api" })
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/tasks?scope=today", strings.NewReader(`{"title":"x"}`))
	req.Header.Set("Authorization", "Bearer token-1")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/api/tasks" || gotQuery != "scope=today" {
		t.Fatalf("upstream path = %q query = %q", gotPath, gotQuery)
	}
	if gotAuth != "Bearer token-1" {
		t.Fatalf("Authorization = %q, want forwarded", gotAuth)
	}
}

func TestAPIProxyWithoutTarget(t *testing.T) {
	handler, _, err := NewHandler("/app")
	if err != nil {
		t.Fatalf("NewHandler() error = %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/bootstrap", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "UPSTREAM_UNAVAILABLE") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

// TestSetupSuccessHook 覆盖 GAP-06：只有经同源反代成功完成 POST /api/setup（201）才回调，
// 其余请求与失败响应不触发暂停解除。
func TestSetupSuccessHook(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/setup" {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"tok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	calls := 0
	handler, _, err := newHandler("/app", func() string { return upstream.URL + "/api" }, func() { calls++ })
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}

	send := func(method, path string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(`{}`))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := send(http.MethodPost, "/api/setup"); code != http.StatusCreated {
		t.Fatalf("POST /api/setup status = %d, want 201", code)
	}
	if calls != 1 {
		t.Fatalf("hook calls = %d, want 1 after successful setup", calls)
	}

	// 其他接口即使 201 也不算初始化完成。
	if code := send(http.MethodPost, "/api/tasks"); code != http.StatusOK {
		t.Fatalf("POST /api/tasks status = %d", code)
	}
	if code := send(http.MethodGet, "/api/setup"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/setup status = %d, want 405", code)
	}
	if calls != 1 {
		t.Fatalf("hook calls = %d, want still 1", calls)
	}
}

// TestSetupSuccessHookSkippedOnFailure 保证 /api/setup 未成功时不回调。
func TestSetupSuccessHookSkippedOnFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"ALREADY_INITIALIZED"}`))
	}))
	defer upstream.Close()

	calls := 0
	handler, _, err := newHandler("/app", func() string { return upstream.URL + "/api" }, func() { calls++ })
	if err != nil {
		t.Fatalf("newHandler() error = %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/setup", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
	if calls != 0 {
		t.Fatalf("hook calls = %d, want 0 for a failed setup", calls)
	}
}
