package syncengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"todo/windows/internal/authguard"
	"todo/windows/internal/connection"
	"todo/windows/internal/localdb"
)

const testToken = "tok-device"

type memTokenStore struct {
	mu    sync.Mutex
	token string
}

func (s *memTokenStore) Load() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == "" {
		return "", errors.New("no token")
	}
	return s.token, nil
}

func (s *memTokenStore) Save(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = token
	return nil
}

func (s *memTokenStore) Delete() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token = ""
	return nil
}

type fakeAPI struct {
	mu             sync.Mutex
	epoch          int64
	loginCount     int
	loginStatus    int
	acceptPassword string
	bootstrapState string
	pullUnauth     bool
	pushUnauth     bool
	pushBatches    []connection.SyncPushRequest
	pullSince      []int64
	pushFn         func(connection.SyncPushRequest) connection.SyncPushResponse
	pullFn         func(int64) connection.SyncPullResponse
}

func (f *fakeAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		state := f.bootstrapState
		f.mu.Unlock()
		if state == "" {
			state = "unverified"
		}
		writeTestJSON(w, http.StatusOK, map[string]string{"state": state})
	})
	mux.HandleFunc("/auth/login", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		f.mu.Lock()
		f.loginCount++
		status := f.loginStatus
		accept := f.acceptPassword
		f.mu.Unlock()
		if accept != "" && payload.Password != accept {
			writeTestJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
			return
		}
		switch status {
		case 0, http.StatusOK:
			writeTestJSON(w, http.StatusOK, map[string]string{"token": testToken})
		case http.StatusLocked:
			writeTestJSON(w, http.StatusLocked, map[string]string{"code": "ACCOUNT_LOCKED", "message": "too many failed login attempts"})
		default:
			writeTestJSON(w, status, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
		}
	})
	mux.HandleFunc("/device", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			writeTestJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
			return
		}
		writeTestJSON(w, http.StatusOK, map[string]any{"id": "dev-1", "status": "active"})
	})
	mux.HandleFunc("/device/bind", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) {
			writeTestJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
			return
		}
		writeTestJSON(w, http.StatusCreated, map[string]any{"id": "dev-1", "status": "active"})
	})
	mux.HandleFunc("/sync/push", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) || f.snapshotPushUnauth() {
			writeTestJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
			return
		}
		var request connection.SyncPushRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeTestJSON(w, http.StatusBadRequest, map[string]string{"code": "BAD", "message": err.Error()})
			return
		}
		f.mu.Lock()
		f.pushBatches = append(f.pushBatches, request)
		epoch := f.epoch
		fn := f.pushFn
		f.mu.Unlock()

		response := connection.SyncPushResponse{ClientBatchID: request.ClientBatchID}
		if fn != nil {
			response = fn(request)
			response.ClientBatchID = request.ClientBatchID
		}
		response.SyncEpoch = epoch
		writeTestJSON(w, http.StatusOK, response)
	})
	mux.HandleFunc("/sync/pull", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r) || f.snapshotPullUnauth() {
			writeTestJSON(w, http.StatusUnauthorized, map[string]string{"code": "UNAUTHORIZED", "message": "unauthorized"})
			return
		}
		since, _ := strconv.ParseInt(r.URL.Query().Get("sinceSeq"), 10, 64)
		f.mu.Lock()
		f.pullSince = append(f.pullSince, since)
		epoch := f.epoch
		fn := f.pullFn
		f.mu.Unlock()

		response := connection.SyncPullResponse{NextSeq: since}
		if fn != nil {
			response = fn(since)
		}
		response.SyncEpoch = epoch
		writeTestJSON(w, http.StatusOK, response)
	})
	return mux
}

func authorized(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+testToken
}

func (f *fakeAPI) snapshotPushUnauth() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pushUnauth
}

func (f *fakeAPI) snapshotPullUnauth() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pullUnauth
}

func (f *fakeAPI) loginHits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loginCount
}

// setBootstrapState 切换 /bootstrap 返回的三态，用于模拟“读取连接时未初始化、随后完成初始化”。
func (f *fakeAPI) setBootstrapState(state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootstrapState = state
}

func (f *fakeAPI) setLoginStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loginStatus = status
}

func writeTestJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func newTestEngine(t *testing.T, api *fakeAPI) (*Engine, *localdb.DB) {
	t.Helper()
	db, err := localdb.Open(filepath.Join(t.TempDir(), "local.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(api.handler())
	t.Cleanup(server.Close)

	engine := New(Options{
		DB:         db,
		Client:     connection.New(),
		ServerURL:  func() string { return server.URL },
		Password:   func() (string, error) { return "password1234", nil },
		DeviceKey:  "device-key-1",
		DeviceName: "测试设备",
		TokenStore: &memTokenStore{},
		Location:   time.UTC,
	})
	return engine, db
}

func enqueueCreate(t *testing.T, db *localdb.DB, opID, tempID, title string) {
	t.Helper()
	payload, _ := json.Marshal(map[string]string{"title": title})
	if _, err := db.Enqueue(context.Background(), localdb.Operation{
		BatchID:           "batch-1",
		ClientOperationID: opID,
		EntityType:        "task",
		Action:            "create",
		EntityID:          tempID,
		TempID:            tempID,
		Origin:            "windows_capture",
		Payload:           payload,
	}); err != nil {
		t.Fatalf("Enqueue(create) error = %v", err)
	}
}

func enqueueUpdate(t *testing.T, db *localdb.DB, opID, taskID string, baseVersion int64) {
	t.Helper()
	version := baseVersion
	if _, err := db.Enqueue(context.Background(), localdb.Operation{
		BatchID:           "batch-1",
		ClientOperationID: opID,
		EntityType:        "task",
		Action:            "update",
		EntityID:          taskID,
		BaseVersion:       &version,
		Origin:            "windows_detail",
		Payload:           json.RawMessage(`{"title":"updated"}`),
	}); err != nil {
		t.Fatalf("Enqueue(update) error = %v", err)
	}
}

// 确认解绑期间与持久化解绑态下，引擎都不得自动登录或绑定，否则 GAP-03 的同键重绑会撤销解绑。
func TestPauseSkipsLoginAndBind(t *testing.T) {
	api := &fakeAPI{}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()

	engine.Pause()
	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() while paused error = %v", err)
	}
	if hits := api.loginHits(); hits != 0 {
		t.Fatalf("paused engine must not login, hits = %d", hits)
	}
	if count, _ := db.PendingCount(ctx); count != 0 {
		t.Fatalf("paused engine must not touch queue, count = %d", count)
	}

	engine.Resume()
	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() after resume error = %v", err)
	}
	if hits := api.loginHits(); hits == 0 {
		t.Fatal("resumed engine should login")
	}
}

func TestDeviceUnboundSkipsLoginAndBind(t *testing.T) {
	api := &fakeAPI{}
	engine, _ := newTestEngine(t, api)
	unbound := true
	engine.opts.DeviceUnbound = func() bool { return unbound }

	if err := engine.SyncNow(context.Background()); err != nil {
		t.Fatalf("SyncNow() with deviceUnbound error = %v", err)
	}
	if hits := api.loginHits(); hits != 0 {
		t.Fatalf("unbound device must not login, hits = %d", hits)
	}
	if state := engine.Status().State; state != StateIdle {
		t.Fatalf("status = %q, want %q", state, StateIdle)
	}

	// 用户显式重新绑定后恢复自动登录。
	unbound = false
	if err := engine.SyncNow(context.Background()); err != nil {
		t.Fatalf("SyncNow() after rebind error = %v", err)
	}
	if hits := api.loginHits(); hits == 0 {
		t.Fatal("rebound device should login again")
	}
}

func TestPushAppliesAndBackfillsTempID(t *testing.T) {
	api := &fakeAPI{}
	api.pushFn = func(request connection.SyncPushRequest) connection.SyncPushResponse {
		if len(request.Operations) != 1 {
			t.Fatalf("operations = %d, want 1", len(request.Operations))
		}
		op := request.Operations[0]
		if op.ClientOperationID != "op-1" || op.Origin != "windows_capture" || op.TempID != "tmp_abc" {
			t.Fatalf("unexpected operation: %+v", op)
		}
		if len(op.Payload) == 0 {
			t.Fatalf("create must carry payload")
		}
		return connection.SyncPushResponse{
			Results: []connection.SyncResult{{
				ClientOperationID: "op-1", Status: "applied", EntityType: "task",
				TempID: "tmp_abc", EntityID: "t_1", Version: int64Ptr(1),
			}},
			IDMappings: []connection.IDMapping{{TempID: "tmp_abc", EntityID: "t_1", EntityType: "task"}},
		}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	enqueueCreate(t, db, "op-1", "tmp_abc", "交作业")
	if err := db.UpsertLocalTask(ctx, localdb.LocalTask{TaskID: "tmp_abc", Title: "交作业"}); err != nil {
		t.Fatalf("UpsertLocalTask() error = %v", err)
	}

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	if count, _ := db.PendingCount(ctx); count != 0 {
		t.Fatalf("queue count = %d, want 0", count)
	}
	task, err := db.GetLocalTask(ctx, "t_1")
	if err != nil {
		t.Fatalf("GetLocalTask(t_1) error = %v", err)
	}
	if task.Version == nil || *task.Version != 1 {
		t.Fatalf("task version = %v, want 1", task.Version)
	}
	if _, err := db.GetLocalTask(ctx, "tmp_abc"); !errors.Is(err, localdb.ErrNotFound) {
		t.Fatalf("temp task should be gone, err = %v", err)
	}
	if engine.Status().Offline {
		t.Fatalf("status should not be offline")
	}
}

func TestPushConflictAndSkippedKeepRestPending(t *testing.T) {
	api := &fakeAPI{}
	api.pushFn = func(request connection.SyncPushRequest) connection.SyncPushResponse {
		return connection.SyncPushResponse{Results: []connection.SyncResult{
			{
				ClientOperationID: "op-1", Status: "conflict", EntityType: "task", EntityID: "t_1",
				Conflict: &connection.SyncConflict{Code: "VERSION_CONFLICT", Message: "记录已被其他端修改", ConflictFields: []string{"title"}},
			},
			{ClientOperationID: "op-2", Status: "skipped", EntityType: "task", EntityID: "t_1"},
		}}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	enqueueUpdate(t, db, "op-1", "t_1", 1)
	enqueueUpdate(t, db, "op-2", "t_1", 1)

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	items, _, err := db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("queue length = %d, want 2", len(items))
	}
	if items[0].State != localdb.StateConflict || items[0].ErrorCode != "VERSION_CONFLICT" {
		t.Fatalf("first op = %+v, want conflict", items[0])
	}
	if len(items[0].ConflictFields) == 0 {
		t.Fatalf("conflict fields should be recorded")
	}
	if items[1].State != localdb.StatePending {
		t.Fatalf("second op state = %s, want pending", items[1].State)
	}
}

func TestPushSplitsIntoBatchesOfHundred(t *testing.T) {
	api := &fakeAPI{}
	api.pushFn = func(request connection.SyncPushRequest) connection.SyncPushResponse {
		response := connection.SyncPushResponse{}
		for _, op := range request.Operations {
			response.Results = append(response.Results, connection.SyncResult{
				ClientOperationID: op.ClientOperationID,
				Status:            "applied",
				EntityType:        "task",
				TempID:            op.TempID,
				EntityID:          "real_" + op.TempID,
				Version:           int64Ptr(1),
			})
		}
		return response
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	for i := 0; i < 101; i++ {
		enqueueCreate(t, db, fmt.Sprintf("op-%03d", i), fmt.Sprintf("tmp_%03d", i), "任务")
	}

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	if len(api.pushBatches) != 2 {
		t.Fatalf("push batches = %d, want 2", len(api.pushBatches))
	}
	if len(api.pushBatches[0].Operations) != 100 || len(api.pushBatches[1].Operations) != 1 {
		t.Fatalf("batch sizes = %d, %d; want 100, 1",
			len(api.pushBatches[0].Operations), len(api.pushBatches[1].Operations))
	}
	if count, _ := db.PendingCount(ctx); count != 0 {
		t.Fatalf("queue count = %d, want 0", count)
	}
}

func TestPullAdvancesCursorAfterWholePage(t *testing.T) {
	api := &fakeAPI{}
	api.pullFn = func(since int64) connection.SyncPullResponse {
		switch since {
		case 0:
			return connection.SyncPullResponse{
				NextSeq: 5, HasMore: true,
				Changes: []connection.SyncChange{{
					EntityType: "task", EntityID: "t_1", Op: "create", ChangeSeq: 5,
					Entity: json.RawMessage(`{"id":"t_1","title":"第一页","priority":"none","status":"active","version":1}`),
				}},
			}
		case 5:
			return connection.SyncPullResponse{
				NextSeq: 9, HasMore: false,
				Changes: []connection.SyncChange{{
					EntityType: "task", EntityID: "t_2", Op: "create", ChangeSeq: 9,
					Entity: json.RawMessage(`{"id":"t_2","title":"第二页","priority":"none","status":"active","version":1}`),
				}},
			}
		default:
			return connection.SyncPullResponse{NextSeq: since}
		}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	meta, err := db.Meta(ctx)
	if err != nil {
		t.Fatalf("Meta() error = %v", err)
	}
	if meta.PullSeq != 9 {
		t.Fatalf("pullSeq = %d, want 9", meta.PullSeq)
	}
	if len(api.pullSince) != 2 || api.pullSince[0] != 0 || api.pullSince[1] != 5 {
		t.Fatalf("pull since = %v, want [0 5]", api.pullSince)
	}
	tasks, err := db.ListLocalTasks(ctx, false)
	if err != nil {
		t.Fatalf("ListLocalTasks() error = %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d, want 2", len(tasks))
	}
}

func TestPushEpochMismatchDropsQueueAndPullsFromZero(t *testing.T) {
	api := &fakeAPI{epoch: 2}
	api.pushFn = func(request connection.SyncPushRequest) connection.SyncPushResponse {
		return connection.SyncPushResponse{Results: []connection.SyncResult{{
			ClientOperationID: request.Operations[0].ClientOperationID,
			Status:            "applied", EntityID: "t_1", Version: int64Ptr(1),
		}}}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	enqueueCreate(t, db, "op-1", "tmp_abc", "任务")
	if err := db.SetMeta(ctx, 4, 1, nil); err != nil {
		t.Fatalf("SetMeta() error = %v", err)
	}

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	if count, _ := db.PendingCount(ctx); count != 0 {
		t.Fatalf("queue count = %d, want 0 after epoch reset", count)
	}
	meta, _ := db.Meta(ctx)
	if meta.Epoch != 2 || meta.PullSeq != 0 {
		t.Fatalf("meta = %+v, want epoch 2 pullSeq 0", meta)
	}
	if len(api.pullSince) != 1 || api.pullSince[0] != 0 {
		t.Fatalf("pull since = %v, want [0]", api.pullSince)
	}
}

func TestPullEpochMismatchResetsCursor(t *testing.T) {
	api := &fakeAPI{epoch: 2}
	api.pullFn = func(since int64) connection.SyncPullResponse {
		if since == 0 {
			return connection.SyncPullResponse{NextSeq: 3}
		}
		return connection.SyncPullResponse{NextSeq: since}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	if err := db.SetMeta(ctx, 7, 1, nil); err != nil {
		t.Fatalf("SetMeta() error = %v", err)
	}

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	if len(api.pullSince) != 2 || api.pullSince[0] != 7 || api.pullSince[1] != 0 {
		t.Fatalf("pull since = %v, want [7 0]", api.pullSince)
	}
	meta, _ := db.Meta(ctx)
	if meta.Epoch != 2 || meta.PullSeq != 3 {
		t.Fatalf("meta = %+v, want epoch 2 pullSeq 3", meta)
	}
}

func TestPullTombstoneKeepsPendingOperation(t *testing.T) {
	api := &fakeAPI{}
	api.pullFn = func(since int64) connection.SyncPullResponse {
		return connection.SyncPullResponse{
			NextSeq: 1,
			Changes: []connection.SyncChange{{
				EntityType: "task", EntityID: "t_1", Op: "delete", ChangeSeq: 1, Version: int64Ptr(2),
			}},
		}
	}
	engine, db := newTestEngine(t, api)
	ctx := context.Background()
	if err := db.UpsertLocalTask(ctx, localdb.LocalTask{TaskID: "t_1", Title: "任务"}); err != nil {
		t.Fatalf("UpsertLocalTask() error = %v", err)
	}
	version := int64(1)
	if _, err := db.Enqueue(ctx, localdb.Operation{
		BatchID: "batch-1", ClientOperationID: "op-1", EntityType: "task", Action: "update",
		EntityID: "t_1", BaseVersion: &version, Origin: "windows_detail",
		Payload: json.RawMessage(`{"title":"改"}`), State: localdb.StateConflict,
	}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v", err)
	}
	items, _, err := db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("queue length = %d, want 1 (must not drop silently)", len(items))
	}
	if items[0].ErrorCode != "GONE" || items[0].ErrorMessage != "记录已删除" || items[0].State != localdb.StateFailed {
		t.Fatalf("queue row = %+v, want GONE/failed", items[0])
	}
	task, err := db.GetLocalTask(ctx, "t_1")
	if err != nil {
		t.Fatalf("GetLocalTask() error = %v", err)
	}
	if task.Status != localdb.ReminderStatusDeleted {
		t.Fatalf("task status = %s, want deleted", task.Status)
	}
}

func TestUnreachableServerMarksOffline(t *testing.T) {
	db, err := localdb.Open(filepath.Join(t.TempDir(), "local.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	engine := New(Options{
		DB:         db,
		Client:     connection.New(),
		ServerURL:  func() string { return url },
		Password:   func() (string, error) { return "password1234", nil },
		DeviceKey:  "device-key-1",
		DeviceName: "测试设备",
		TokenStore: &memTokenStore{},
		Location:   time.UTC,
	})
	if err := engine.SyncNow(context.Background()); err == nil {
		t.Fatalf("SyncNow() should fail when server is unreachable")
	}
	status := engine.Status()
	if !status.Offline || status.State != StateOffline {
		t.Fatalf("status = %+v, want offline", status)
	}
}

func int64Ptr(value int64) *int64 { return &value }

func newTestGuard() *authguard.Guard {
	return authguard.New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, func() string {
		return "test-credential"
	})
}

func TestInvalidPasswordPausesAutomaticLogin(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusUnauthorized}
	engine, _ := newTestEngine(t, api)
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail with wrong password")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 after first failure", hits)
	}

	// 普通同步唤醒（定时或业务写入触发）不得重置暂停，也不能再消耗服务端失败次数。
	for i := 0; i < 3; i++ {
		if err := engine.SyncNow(ctx); err == nil {
			t.Fatalf("SyncNow() should keep returning the paused error")
		}
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 while paused", hits)
	}

	status := engine.Status()
	if status.Offline {
		t.Fatalf("credential failure must not be reported as offline")
	}
	if status.AuthError == nil || status.AuthError.Code != authguard.CodeInvalidPassword {
		t.Fatalf("status.AuthError = %+v, want invalid_password", status.AuthError)
	}
	if pause := guard.Pause(engine.opts.ServerURL()); pause == nil {
		t.Fatalf("guard should hold a pause for the failed credential")
	}
}

func TestPauseSurvivesBackgroundWakeLoop(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusUnauthorized}
	engine, _ := newTestEngine(t, api)
	engine.opts.Guard = newTestGuard()
	engine.interval = 20 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine.Start(ctx)
	t.Cleanup(engine.Stop)

	time.Sleep(120 * time.Millisecond)
	engine.Wake()
	engine.Wake()
	time.Sleep(80 * time.Millisecond)
	engine.Stop()

	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 even after repeated background wakes", hits)
	}
}

func TestCredentialUpdateResumesSync(t *testing.T) {
	api := &fakeAPI{acceptPassword: "new-password-1234"}
	engine, _ := newTestEngine(t, api)
	credentialVersion := "credential-v1"
	engine.opts.Guard = authguard.New(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		nil,
		func() string { return credentialVersion },
	)
	password := "old-password-1234"
	engine.opts.Password = func() (string, error) { return password, nil }
	ctx := context.Background()

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail with the old password")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	// 保存凭据会轮换随机凭据版本；版本变化后旧暂停失效，后台恢复尝试。
	password = "new-password-1234"
	credentialVersion = "credential-v2"
	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v, want recovery after credential update", err)
	}
	if hits := api.loginHits(); hits != 2 {
		t.Fatalf("login requests = %d, want 2 (one retry after credential update)", hits)
	}
	if status := engine.Status(); status.AuthError != nil {
		t.Fatalf("status.AuthError = %+v, want cleared", status.AuthError)
	}
	if pause := engine.opts.Guard.Pause(engine.opts.ServerURL()); pause != nil {
		t.Fatalf("guard should be cleared after successful login, got %+v", pause)
	}
}

func TestAccountLockedPausesWithRetryTime(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusLocked}
	engine, _ := newTestEngine(t, api)
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()

	err := engine.SyncNow(ctx)
	if connErr := connection.AsError(err); connErr.Code != connection.CodeAccountLocked {
		t.Fatalf("SyncNow() error = %v, want account_locked", err)
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}

	pause := guard.Pause(engine.opts.ServerURL())
	if pause == nil || pause.Until.IsZero() {
		t.Fatalf("pause = %+v, want account_locked with retry time", pause)
	}
	if wait := time.Until(pause.Until); wait < 14*time.Minute || wait > 16*time.Minute {
		t.Fatalf("pause wait = %v, want about 15 minutes", wait)
	}

	status := engine.Status()
	if status.AuthError == nil || status.AuthError.Code != authguard.CodeAccountLocked {
		t.Fatalf("status.AuthError = %+v, want account_locked", status.AuthError)
	}
	if status.AuthError.RetryAt == "" {
		t.Fatalf("status.AuthError.RetryAt should carry the retry time")
	}

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should stay paused during the lock window")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 during lock window", hits)
	}
}

func TestPullRefreshFailurePausesLogin(t *testing.T) {
	api := &fakeAPI{pullUnauth: true, loginStatus: http.StatusUnauthorized}
	store := &memTokenStore{}
	if err := store.Save(testToken); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	engine, _ := newTestEngine(t, api)
	engine.opts.TokenStore = store
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail when session refresh is rejected")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 refresh attempt", hits)
	}
	pause := guard.Pause(engine.opts.ServerURL())
	if pause == nil || pause.Source != "sync.refresh" {
		t.Fatalf("pause = %+v, want source sync.refresh", pause)
	}

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should keep failing while paused")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 after pull-refresh pause", hits)
	}
}

func TestPushRefreshFailurePausesLogin(t *testing.T) {
	api := &fakeAPI{pushUnauth: true, loginStatus: http.StatusUnauthorized}
	store := &memTokenStore{}
	if err := store.Save(testToken); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	engine, db := newTestEngine(t, api)
	engine.opts.TokenStore = store
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()
	enqueueCreate(t, db, "op-1", "tmp_abc", "任务")

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail when push session refresh is rejected")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1 refresh attempt", hits)
	}
	if pause := guard.Pause(engine.opts.ServerURL()); pause == nil {
		t.Fatalf("guard should pause after push refresh failure")
	}

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should keep failing while paused")
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 after push-refresh pause", hits)
	}
	if count, _ := db.PendingCount(ctx); count != 1 {
		t.Fatalf("pending queue = %d, want 1 (queue must be preserved)", count)
	}
}

func TestNetworkFailureDoesNotPauseAuthentication(t *testing.T) {
	db, err := localdb.Open(filepath.Join(t.TempDir(), "local.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()

	guard := newTestGuard()
	engine := New(Options{
		DB:         db,
		Client:     connection.New(),
		ServerURL:  func() string { return url },
		Password:   func() (string, error) { return "password1234", nil },
		DeviceKey:  "device-key-1",
		DeviceName: "测试设备",
		TokenStore: &memTokenStore{},
		Location:   time.UTC,
		Guard:      guard,
	})
	if err := engine.SyncNow(context.Background()); err == nil {
		t.Fatalf("SyncNow() should fail when server is unreachable")
	}
	status := engine.Status()
	if !status.Offline || status.AuthError != nil {
		t.Fatalf("status = %+v, want offline without auth pause", status)
	}
	if pause := guard.Pause(url); pause != nil {
		t.Fatalf("network failure must not pause authentication, got %+v", pause)
	}
}

// TestUninitializedServerDoesNotPauseLogin 覆盖 GAP-06 路径二：首次 ensureSession 时
// 服务端未初始化返回 401，不得登记 invalid_password 暂停。
func TestUninitializedServerDoesNotPauseLogin(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusUnauthorized, bootstrapState: "uninitialized"}
	engine, _ := newTestEngine(t, api)
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()

	err := engine.SyncNow(ctx)
	if connErr := connection.AsError(err); connErr.Code != connection.CodeUninitialized {
		t.Fatalf("SyncNow() error = %v, want server_uninitialized", err)
	}
	if pause := guard.Pause(engine.opts.ServerURL()); pause != nil {
		t.Fatalf("uninitialized server must not pause automatic login, got %+v", pause)
	}
	status := engine.Status()
	if status.AuthError != nil {
		t.Fatalf("status.AuthError = %+v, want nil for uninitialized server", status.AuthError)
	}
	if status.Offline {
		t.Fatalf("uninitialized server must not be reported as offline")
	}

	// 未初始化期间重复同步：仍然不产生暂停记录。
	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should keep failing while the server is uninitialized")
	}
	if pause := guard.Pause(engine.opts.ServerURL()); pause != nil {
		t.Fatalf("repeated uninitialized attempts must not pause, got %+v", pause)
	}
}

// TestUninitializedPauseClearedAfterSetup 覆盖 GAP-06：旧版本按 401 登记的 invalid_password
// 暂停在服务端仍为 uninitialized 时被自动解除；初始化完成后无需手动重试即可恢复同步。
func TestUninitializedPauseClearedAfterSetup(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusUnauthorized, bootstrapState: "uninitialized"}
	engine, _ := newTestEngine(t, api)
	guard := newTestGuard()
	engine.opts.Guard = guard
	serverURL := engine.opts.ServerURL()
	ctx := context.Background()

	// 模拟旧版本遗留的暂停记录（来源正是首启流程里的 401）。
	guard.Failed(serverURL, "sync.login", authguard.CodeInvalidPassword, "访问密码错误", 0)
	if pause := guard.Pause(serverURL); pause == nil {
		t.Fatalf("precondition: expected a stale invalid_password pause")
	}

	// 仍处于未初始化：本轮同步自动解除暂停，不再要求手动重试。
	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail while the server is uninitialized")
	}
	if pause := guard.Pause(serverURL); pause != nil {
		t.Fatalf("stale pause should be cleared for an uninitialized server, got %+v", pause)
	}
	if status := engine.Status(); status.AuthError != nil {
		t.Fatalf("status.AuthError = %+v, want nil after clearing", status.AuthError)
	}

	// 初始化完成：无需任何显式 retry，下一轮同步直接成功。
	api.setBootstrapState("unverified")
	api.setLoginStatus(http.StatusOK)
	if err := engine.SyncNow(ctx); err != nil {
		t.Fatalf("SyncNow() error = %v, want recovery after setup", err)
	}
	if pause := guard.Pause(serverURL); pause != nil {
		t.Fatalf("guard should stay clear after setup, got %+v", pause)
	}
	if status := engine.Status(); status.AuthError != nil || status.Offline {
		t.Fatalf("status = %+v, want synced without auth error", status)
	}
}

// TestInitializedServerStillPausesOnRealWrongPassword 锁定 GAP-06 的反向约束：
// 服务端已初始化时真实 401 仍登记暂停，不会因为本次修复而放宽。
func TestInitializedServerStillPausesOnRealWrongPassword(t *testing.T) {
	api := &fakeAPI{loginStatus: http.StatusUnauthorized, bootstrapState: "unverified"}
	engine, _ := newTestEngine(t, api)
	guard := newTestGuard()
	engine.opts.Guard = guard
	ctx := context.Background()

	if err := engine.SyncNow(ctx); err == nil {
		t.Fatalf("SyncNow() should fail with the wrong password")
	}
	pause := guard.Pause(engine.opts.ServerURL())
	if pause == nil || pause.Code != authguard.CodeInvalidPassword {
		t.Fatalf("pause = %+v, want invalid_password for an initialized server", pause)
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want 1", hits)
	}
	for i := 0; i < 2; i++ {
		if err := engine.SyncNow(ctx); err == nil {
			t.Fatalf("SyncNow() should keep returning the paused error")
		}
	}
	if hits := api.loginHits(); hits != 1 {
		t.Fatalf("login requests = %d, want still 1 while paused", hits)
	}
}
