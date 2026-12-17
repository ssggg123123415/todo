package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"todo/api/internal/api"
	"todo/api/internal/config"
	"todo/api/internal/db"
	"todo/api/internal/store"
)

// baselineVersion 与 main.Version 缺省值保持一致，用于断言 /api/healthz 回显。
const baselineVersion = "dev"

const wantJSONContentType = "application/json; charset=utf-8"

// newBaselineHandler 用 t.TempDir() 下的全新数据库构建完整路由，
// 不读取也不写入 services/api/data/app.db，不监听任何端口。
func newBaselineHandler(t *testing.T) http.Handler {
	t.Helper()
	handler, _ := newTestServer(t)
	return handler
}

// newTestServer 与 newBaselineHandler 使用同一份临时库，同时返回 store 以便
// 测试直接模拟本机运维命令（如 todo-admin reset-password）。
func newTestServer(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	repoRoot := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..")

	cfg := config.Config{
		DBPath:              filepath.Join(t.TempDir(), "todo.db"),
		MigrationsDir:       filepath.Join(repoRoot, "db"),
		OpenAPIPath:         filepath.Join(repoRoot, "openapi", "openapi.yaml"),
		GlobalRatePerMinute: 300,
		MaxBodyBytes:        1 << 20,
	}

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open temp database: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	if err := db.Migrate(context.Background(), database, cfg.MigrationsDir); err != nil {
		t.Fatalf("migrate temp database: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.New(database)
	server, err := api.New(cfg, st, logger, baselineVersion)
	if err != nil {
		t.Fatalf("create api server: %v", err)
	}
	return server.Handler(), st
}

func doRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	request := httptest.NewRequest(method, target, reader)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder
}

type errorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func decodeErrorResponse(t *testing.T, recorder *httptest.ResponseRecorder) errorResponse {
	t.Helper()
	var body errorResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body %q: %v", recorder.Body.String(), err)
	}
	return body
}

func assertJSONError(t *testing.T, recorder *httptest.ResponseRecorder, wantStatus int, wantCode, wantMessage string) {
	t.Helper()
	if recorder.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body %q)", recorder.Code, wantStatus, recorder.Body.String())
	}
	if got := recorder.Header().Get("Content-Type"); got != wantJSONContentType {
		t.Fatalf("Content-Type = %q, want %q", got, wantJSONContentType)
	}
	body := decodeErrorResponse(t, recorder)
	if body.Code != wantCode {
		t.Fatalf("code = %q, want %q", body.Code, wantCode)
	}
	if body.Message != wantMessage {
		t.Fatalf("message = %q, want %q", body.Message, wantMessage)
	}
}

// TestRoutingContractBaseline 固化 DEF-001 手工复验的 V0～V6 请求。
// 证据：技术负责人对接/evidence/DEF-001-2026-12-01/V0.txt～V6.txt。
func TestRoutingContractBaseline(t *testing.T) {
	handler := newBaselineHandler(t)

	t.Run("V0 healthz returns 200 JSON", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodGet, "/api/healthz", "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("Content-Type"); got != wantJSONContentType {
			t.Fatalf("Content-Type = %q, want %q", got, wantJSONContentType)
		}
		var body struct {
			Status  string `json:"status"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode health body %q: %v", recorder.Body.String(), err)
		}
		if body.Status != "ok" {
			t.Fatalf("status field = %q, want %q", body.Status, "ok")
		}
		if body.Version != baselineVersion {
			t.Fatalf("version field = %q, want %q", body.Version, baselineVersion)
		}
	})

	t.Run("V1 unknown api path returns 404 JSON", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodGet, "/api/unknown", "")
		assertJSONError(t, recorder, http.StatusNotFound, "NOT_FOUND", "resource not found")
	})

	t.Run("V2 api slash returns 404 JSON", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodGet, "/api/", "")
		assertJSONError(t, recorder, http.StatusNotFound, "NOT_FOUND", "resource not found")
	})

	t.Run("V3 api without slash currently returns 301", func(t *testing.T) {
		// 派工卡 2.2 的 V3 期望是 404 JSON，但 ServeMux 对已注册的 /api/
		// 会先做尾部斜杠规整，实际返回 301 Moved Permanently，Location=/api/。
		// 2026-12-03 复验证据 V3.txt 实测同为 301。
		// 技术负责人 2026-12-03 已裁定该 301 属 ServeMux 尾斜杠规整、AC-G05 不覆盖，
		// 按现状固化此行为，不改路由；裁定见
		// 技术负责人对接/12.3对接/DEF-001-V3与PK-01口径裁定-2026-12-03.md 第一节。
		recorder := doRequest(t, handler, http.MethodGet, "/api", "")
		if recorder.Code != http.StatusMovedPermanently {
			t.Fatalf("status = %d, want 301 (body %q)", recorder.Code, recorder.Body.String())
		}
		if got := recorder.Header().Get("Location"); got != "/api/" {
			t.Fatalf("Location = %q, want %q", got, "/api/")
		}
		if got := recorder.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("Content-Type = %q, want text/html redirect body", got)
		}
	})

	t.Run("V4 POST unknown api path returns 404 JSON", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodPost, "/api/unknown", "{}")
		assertJSONError(t, recorder, http.StatusNotFound, "NOT_FOUND", "resource not found")
	})

	t.Run("V5 PUT api tasks returns 405 with Allow", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodPut, "/api/tasks", "")
		assertJSONError(t, recorder, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		if got := recorder.Header().Get("Allow"); got != "GET, POST" {
			t.Fatalf("Allow = %q, want %q", got, "GET, POST")
		}
	})

	t.Run("V6 unknown non-api path returns 404 JSON", func(t *testing.T) {
		recorder := doRequest(t, handler, http.MethodGet, "/totally-unknown", "")
		assertJSONError(t, recorder, http.StatusNotFound, "NOT_FOUND", "resource not found")
	})
}
