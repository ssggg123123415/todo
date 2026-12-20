package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"todo/windows/internal/connection"
	"todo/windows/internal/credentials"
	"todo/windows/internal/localdb"
	"todo/windows/internal/syncengine"
)

// enqueueUnbindTestOp 直接写入一条待同步任务，避免依赖解析服务端。
func enqueueUnbindTestOp(t *testing.T, app *App) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"title": "买牛奶"})
	if _, err := app.db.Enqueue(context.Background(), localdb.Operation{
		BatchID:           "batch-1",
		ClientOperationID: "op-1",
		EntityType:        "task",
		Action:            "create",
		EntityID:          "tmp_op1",
		TempID:            "tmp_op1",
		Origin:            "windows_capture",
		Payload:           payload,
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}
}

const testDeviceToken = "tok-device-1"

// newUnbindServer 返回只处理确认解绑的测试服务端；hits 记录调用次数，body 记录最后一次请求体。
func newUnbindServer(t *testing.T, status int, code string) (*httptest.Server, *int32, *map[string]any) {
	t.Helper()
	var hits int32
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/device/unbind-confirmations" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		atomic.AddInt32(&hits, 1)
		_ = json.NewDecoder(r.Body).Decode(&body)
		if status == http.StatusNoContent {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": "服务端判定"})
	}))
	t.Cleanup(server.Close)
	return server, &hits, &body
}

// newUnbindTestApp 在测试 App 上配置连接、设备令牌与同步引擎（未启动）。
func newUnbindTestApp(t *testing.T, serverURL string) *App {
	t.Helper()
	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(serverURL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	if err := credentials.SaveDeviceToken(app.dataDir, testDeviceToken); err != nil {
		t.Fatalf("SaveDeviceToken() error = %v", err)
	}
	app.engine = syncengine.New(syncengine.Options{
		DB:         app.db,
		Client:     app.conn,
		ServerURL:  func() string { return serverURL + "/api" },
		Password:   func() (string, error) { return testPassword, nil },
		DeviceKey:  "device-key-1",
		DeviceName: "测试设备",
		TokenStore: deviceTokenStore{dir: app.dataDir},
		Location:   time.UTC,
	})
	return app
}

func TestConfirmUnbindBlocksPendingQueue(t *testing.T) {
	server, hits, _ := newUnbindServer(t, http.StatusNoContent, "")
	app := newUnbindTestApp(t, server.URL)
	ctx := context.Background()

	enqueueUnbindTestOp(t, app)

	result, err := app.ConfirmUnbind(ctx)
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["confirmed"] != false || payload["blocked"] != true || payload["reason"] != "LOCAL_DATA_PENDING" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if payload["pendingCount"] != 1 {
		t.Fatalf("pendingCount = %+v, want 1", payload["pendingCount"])
	}
	counts, ok := payload["counts"].(map[string]any)
	if !ok || counts["pending"] != 1 || counts["total"] != 1 {
		t.Fatalf("unexpected counts: %+v", payload["counts"])
	}
	if atomic.LoadInt32(hits) != 0 {
		t.Fatalf("blocked confirm must not call server, hits = %d", *hits)
	}
	if app.isDeviceUnbound() {
		t.Fatal("blocked confirm must not persist unbind state")
	}
}

func TestConfirmUnbindBlocksCaptureDraft(t *testing.T) {
	server, hits, _ := newUnbindServer(t, http.StatusNoContent, "")
	app := newUnbindTestApp(t, server.URL)
	ctx := context.Background()

	if err := app.settings.SetCaptureDraft("明天 19:00 #课程 复习"); err != nil {
		t.Fatalf("SetCaptureDraft() error = %v", err)
	}

	result, err := app.ConfirmUnbind(ctx)
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["blocked"] != true || payload["hasDraft"] != true || payload["pendingCount"] != 0 {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if atomic.LoadInt32(hits) != 0 {
		t.Fatalf("blocked confirm must not call server, hits = %d", *hits)
	}
	if app.settings.CaptureDraft() == "" {
		t.Fatal("blocked confirm must keep the draft")
	}
}

func TestConfirmUnbindSucceedsAndPersistsUnboundState(t *testing.T) {
	server, hits, body := newUnbindServer(t, http.StatusNoContent, "")
	app := newUnbindTestApp(t, server.URL)
	ctx := context.Background()

	result, err := app.ConfirmUnbind(ctx)
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["confirmed"] != true {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if atomic.LoadInt32(hits) != 1 {
		t.Fatalf("server hits = %d, want 1", *hits)
	}
	if (*body)["localQueueEmpty"] != true || (*body)["draftEmpty"] != true {
		t.Fatalf("unexpected assertions sent: %+v", *body)
	}
	if !app.isDeviceUnbound() {
		t.Fatal("device unbind state should be persisted")
	}
	if _, err := credentials.LoadDeviceToken(app.dataDir); err == nil {
		t.Fatal("device token should be removed after unbind")
	}
	if app.engine == nil || !app.engine.Paused() {
		t.Fatal("sync engine must stay paused after unbind")
	}
}

func TestConfirmUnbindNotPendingPassthrough(t *testing.T) {
	server, _, _ := newUnbindServer(t, http.StatusConflict, "UNBIND_NOT_PENDING")
	app := newUnbindTestApp(t, server.URL)

	result, err := app.ConfirmUnbind(context.Background())
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["confirmed"] != false || payload["reason"] != "UNBIND_NOT_PENDING" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if app.isDeviceUnbound() {
		t.Fatal("stale request must not persist unbind state")
	}
	if app.engine.Paused() {
		t.Fatal("engine should resume after UNBIND_NOT_PENDING")
	}
}

func TestConfirmUnbindServerLocalDataPendingResumesSync(t *testing.T) {
	server, _, _ := newUnbindServer(t, http.StatusConflict, "LOCAL_DATA_PENDING")
	app := newUnbindTestApp(t, server.URL)

	result, err := app.ConfirmUnbind(context.Background())
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["blocked"] != true || payload["reason"] != "LOCAL_DATA_PENDING" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if app.engine.Paused() {
		t.Fatal("engine should resume after server-side LOCAL_DATA_PENDING")
	}
	if app.isDeviceUnbound() {
		t.Fatal("blocked confirm must not persist unbind state")
	}
}

func TestConfirmUnbindReportsTransportFailureAndKeepsQueue(t *testing.T) {
	server, _, _ := newUnbindServer(t, http.StatusUnauthorized, "UNAUTHORIZED")
	app := newUnbindTestApp(t, server.URL)
	ctx := context.Background()

	enqueueUnbindTestOp(t, app)
	// 队列非空时仍在本地阻断，不会走到网络。
	result, err := app.ConfirmUnbind(ctx)
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	if result.(map[string]any)["blocked"] != true {
		t.Fatalf("unexpected result: %+v", result)
	}

	// 清空队列后，401 以失败结果返回并保持未解绑。
	ops, err := app.db.PendingOperations(ctx, 10)
	if err != nil || len(ops) == 0 {
		t.Fatalf("PendingOperations() = %v, err = %v", ops, err)
	}
	if err := app.db.DeleteOperation(ctx, ops[0].ID); err != nil {
		t.Fatalf("DeleteOperation() error = %v", err)
	}
	result, err = app.ConfirmUnbind(ctx)
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["confirmed"] != false || payload["reason"] != connection.CodeUnauthorized {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if app.engine.Paused() {
		t.Fatal("engine should resume after transport failure")
	}
	if app.isDeviceUnbound() {
		t.Fatal("failed confirm must not persist unbind state")
	}
}

func TestConfirmUnbindWithoutDeviceSession(t *testing.T) {
	server, hits, _ := newUnbindServer(t, http.StatusNoContent, "")
	app := newUnbindTestApp(t, server.URL)
	if err := credentials.DeleteDeviceToken(app.dataDir); err != nil {
		t.Fatalf("DeleteDeviceToken() error = %v", err)
	}

	result, err := app.ConfirmUnbind(context.Background())
	if err != nil {
		t.Fatalf("ConfirmUnbind() error = %v", err)
	}
	payload := result.(map[string]any)
	if payload["confirmed"] != false || payload["reason"] != "device_session_missing" {
		t.Fatalf("unexpected result: %+v", payload)
	}
	if atomic.LoadInt32(hits) != 0 {
		t.Fatalf("missing session must not call server, hits = %d", *hits)
	}
}

func TestSaveConnectionClearsUnbindState(t *testing.T) {
	server, _, _ := newUnbindServer(t, http.StatusNoContent, "")
	app := newUnbindTestApp(t, server.URL)

	if err := app.settings.SetDeviceUnbound(true); err != nil {
		t.Fatalf("SetDeviceUnbound() error = %v", err)
	}
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}
	if app.isDeviceUnbound() {
		t.Fatal("saving connection must clear the persisted unbind state")
	}
}
