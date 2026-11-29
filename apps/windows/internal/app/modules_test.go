package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"todo/windows/internal/connection"
)

func moduleState(t *testing.T, result any, module string) any {
	t.Helper()
	payload, ok := result.(map[string]any)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	items, ok := payload["items"].([]map[string]any)
	if !ok {
		t.Fatalf("unexpected items type %T", payload["items"])
	}
	for _, item := range items {
		if item["module"] == module {
			return item["enabled"]
		}
	}
	t.Fatalf("module %q missing from %+v", module, items)
	return nil
}

func TestModulesUnavailableWithoutConnection(t *testing.T) {
	app := newCaptureTestApp(t)
	app.conn = connection.New()

	result, err := app.Modules(context.Background())
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["available"] != false || payload["reason"] != "unconfigured" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if state := moduleState(t, result, "tasks"); state != nil {
		t.Fatalf("unknown module state should be nil, got %+v", state)
	}
}

func TestModulesListsServerState(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules":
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

	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}

	result, err := app.Modules(context.Background())
	if err != nil {
		t.Fatalf("Modules() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["available"] != true {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if state := moduleState(t, result, "finance"); state != false {
		t.Fatalf("finance enabled = %+v, want false", state)
	}
}

func TestSetModuleEnabledBlocksPendingQueue(t *testing.T) {
	app := newCaptureTestApp(t)
	app.conn = connection.New()
	ctx := context.Background()

	if _, err := app.CaptureCommit(ctx, "买牛奶"); err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}

	result, err := app.SetModuleEnabled(ctx, "tasks", false)
	if err != nil {
		t.Fatalf("SetModuleEnabled() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["applied"] != false || payload["blocked"] != true || payload["reason"] != "LOCAL_DATA_PENDING" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if payload["pendingCount"] != 1 {
		t.Fatalf("pendingCount = %+v, want 1", payload["pendingCount"])
	}
}

func TestSetModuleEnabledBlocksCaptureDraft(t *testing.T) {
	app := newCaptureTestApp(t)
	app.conn = connection.New()
	ctx := context.Background()

	if err := app.settings.SetCaptureDraft("明天 19:00 #课程 复习"); err != nil {
		t.Fatalf("SetCaptureDraft() error = %v", err)
	}

	result, err := app.SetModuleEnabled(ctx, "finance", false)
	if err != nil {
		t.Fatalf("SetModuleEnabled() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["blocked"] != true || payload["hasDraft"] != true || payload["pendingCount"] != 0 {
		t.Fatalf("unexpected result: %+v", payload)
	}
}

func TestSetModuleEnabledUsesServerResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules/tasks":
			if r.Method != http.MethodPatch {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"module": "tasks", "enabled": false, "updatedAt": "2026-11-28T00:00:00Z",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}

	result, err := app.SetModuleEnabled(context.Background(), "tasks", false)
	if err != nil {
		t.Fatalf("SetModuleEnabled() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["applied"] != true {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if state := moduleState(t, result, "tasks"); state != false {
		t.Fatalf("tasks enabled = %+v, want false", state)
	}
}

func TestSetModuleEnabledKeepsServerStateOnFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
		case "/api/modules/health":
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "RESTORE_IN_PROGRESS", "message": "restore in progress"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	app.storeModules([]connection.ModuleSetting{{Module: "health", Enabled: true}})

	result, err := app.SetModuleEnabled(context.Background(), "health", false)
	if err != nil {
		t.Fatalf("SetModuleEnabled() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["applied"] != false || payload["reason"] != connection.CodeRestoreInProgress {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if state := moduleState(t, result, "health"); state != true {
		t.Fatalf("health enabled = %+v, want unchanged true", state)
	}
}
