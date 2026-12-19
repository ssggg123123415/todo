package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"todo/windows/internal/capture"
	"todo/windows/internal/config"
	"todo/windows/internal/connection"
	"todo/windows/internal/localdb"
)

const testPassword = "abcdefghijkl"

func newCaptureTestApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	settings, err := config.Open(dir)
	if err != nil {
		t.Fatalf("config.Open() error = %v", err)
	}
	database, err := localdb.Open(filepath.Join(dir, "local.db"))
	if err != nil {
		t.Fatalf("localdb.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return &App{
		dataDir:  dir,
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		settings: settings,
		db:       database,
	}
}

func TestCaptureCommitQueuesCompleteTask(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	result, err := app.CaptureCommit(ctx, "明天 19:00 交作业 !高")
	if err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["queued"] != true {
		t.Fatalf("unexpected commit result: %+v", result)
	}

	items, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil {
		t.Fatalf("ListQueue() error = %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("queue length = %d", len(items))
	}
	item := items[0]
	if item.EntityType != "task" || item.Action != "create" || item.Origin != "windows_capture" {
		t.Fatalf("unexpected queue item: %+v", item)
	}
	if item.TempID == "" || item.EntityID != item.TempID {
		t.Fatalf("create must carry temp id: %+v", item)
	}
	var task map[string]any
	if err := json.Unmarshal(item.Payload, &task); err != nil {
		t.Fatalf("payload decode error = %v", err)
	}
	expectedDate := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	if task["title"] != "交作业" || task["priority"] != "high" || task["dueDate"] != expectedDate {
		t.Fatalf("unexpected payload: %+v", task)
	}
	if app.settings.CaptureDraft() != "" {
		t.Fatalf("draft not cleared after queue: %q", app.settings.CaptureDraft())
	}
}

func TestCaptureCommitKeepsDraftWhenAmbiguous(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	result, err := app.CaptureCommit(ctx, "#课程 复习第三章")
	if err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["queued"] != false || payload["draft"] != true {
		t.Fatalf("unexpected commit result: %+v", result)
	}
	if app.settings.CaptureDraft() != "#课程 复习第三章" {
		t.Fatalf("draft = %q", app.settings.CaptureDraft())
	}
	count, err := app.db.PendingCount(ctx)
	if err != nil || count != 0 {
		t.Fatalf("PendingCount() = %d, err=%v", count, err)
	}
}

// TestCaptureCommitExplicitFieldsQueuesSubmittedValues 覆盖 GAP-01 W2/W7：
// 提供 fields 时按用户确认后的字段入队，不再用原文重解析覆盖编辑。
func TestCaptureCommitExplicitFieldsQueuesSubmittedValues(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	title := "买牛奶（离线）"
	dueDate := "2026-12-20"
	dueTime := "10:00"
	priority := "high"
	result, err := app.CaptureCommitWithOptions(ctx, "明天 10:00 买牛奶", capture.CommitOptions{
		Fields: &capture.TaskFields{
			Title:    title,
			DueDate:  &dueDate,
			DueTime:  &dueTime,
			Priority: &priority,
		},
	})
	if err != nil {
		t.Fatalf("CaptureCommitWithOptions() error = %v", err)
	}
	body, ok := result.(map[string]any)
	if !ok || body["queued"] != true {
		t.Fatalf("unexpected commit result: %+v", result)
	}

	items, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("queue length = %d, err = %v", len(items), err)
	}
	var task capture.TaskCreatePayload
	if err := json.Unmarshal(items[0].Payload, &task); err != nil {
		t.Fatalf("payload decode error = %v", err)
	}
	if task.Title != title || task.Priority != "high" || task.Status != "active" {
		t.Fatalf("payload should follow submitted fields: %+v", task)
	}
	if task.DueDate == nil || *task.DueDate != dueDate || task.DueTime == nil || *task.DueTime != dueTime {
		t.Fatalf("due fields should follow submitted fields: %+v", task)
	}
	if app.settings.CaptureDraft() != "" {
		t.Fatalf("draft not cleared after queue: %q", app.settings.CaptureDraft())
	}
}

// TestCaptureCommitIsIdempotentByClientOperationID 覆盖 GAP-01 W3/W7：
// 同一笔提交重试复用同一 clientOperationId，不产生第二条队列行。
func TestCaptureCommitIsIdempotentByClientOperationID(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	title := "买牛奶"
	options := capture.CommitOptions{
		Fields:            &capture.TaskFields{Title: title},
		ClientOperationID: "op-fixed-1",
	}
	first, err := app.CaptureCommitWithOptions(ctx, "买牛奶", options)
	if err != nil {
		t.Fatalf("first commit error = %v", err)
	}
	firstBody := first.(map[string]any)
	if firstBody["queued"] != true || firstBody["duplicate"] != nil {
		t.Fatalf("unexpected first result: %+v", firstBody)
	}

	second, err := app.CaptureCommitWithOptions(ctx, "买牛奶", options)
	if err != nil {
		t.Fatalf("second commit error = %v", err)
	}
	secondBody := second.(map[string]any)
	if secondBody["queued"] != true || secondBody["duplicate"] != true || secondBody["pendingCount"] != 1 {
		t.Fatalf("retry should reuse existing operation: %+v", secondBody)
	}

	items, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("retry must not enqueue twice: %d, err = %v", len(items), err)
	}
	if items[0].ClientOperationID != "op-fixed-1" {
		t.Fatalf("clientOperationId = %q", items[0].ClientOperationID)
	}
	firstOp := firstBody["operation"].(map[string]any)
	secondOp := secondBody["operation"].(map[string]any)
	if firstOp["tempId"] != secondOp["tempId"] {
		t.Fatalf("duplicate response should reuse tempId: %+v vs %+v", firstOp, secondOp)
	}
}

// TestCaptureCommitFieldsKeepDraftWhenModuleDisabled 覆盖 GAP-01 W4/W7：
// 本地已知任务模块停用时，显式字段提交只保留草稿。
func TestCaptureCommitFieldsKeepDraftWhenModuleDisabled(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()
	if err := app.db.UpsertLocalModule(ctx, "tasks", false, time.Now().UTC()); err != nil {
		t.Fatalf("UpsertLocalModule() error = %v", err)
	}

	result, err := app.CaptureCommitWithOptions(ctx, "买牛奶", capture.CommitOptions{
		Fields: &capture.TaskFields{Title: "买牛奶"},
	})
	if err != nil {
		t.Fatalf("CaptureCommitWithOptions() error = %v", err)
	}
	body, ok := result.(map[string]any)
	if !ok || body["queued"] != false || body["draft"] != true {
		t.Fatalf("disabled module should keep draft: %+v", result)
	}
	if app.settings.CaptureDraft() != "买牛奶" {
		t.Fatalf("draft = %q", app.settings.CaptureDraft())
	}
	if count, err := app.db.PendingCount(ctx); err != nil || count != 0 {
		t.Fatalf("PendingCount() = %d, err = %v", count, err)
	}
}

// TestCaptureCommitFieldsKeepDraftWhenProjectUnresolved 覆盖 GAP-01 §三边界：
// 只有项目名、没有 projectId 时不做离线猜测，保留草稿。
func TestCaptureCommitFieldsKeepDraftWhenProjectUnresolved(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	projectName := "课程"
	result, err := app.CaptureCommitWithOptions(ctx, "#课程 复习", capture.CommitOptions{
		Fields: &capture.TaskFields{Title: "复习", ProjectName: &projectName},
	})
	if err != nil {
		t.Fatalf("CaptureCommitWithOptions() error = %v", err)
	}
	body, ok := result.(map[string]any)
	if !ok || body["queued"] != false || body["draft"] != true {
		t.Fatalf("unresolved project should keep draft: %+v", result)
	}
	if app.settings.CaptureDraft() != "#课程 复习" {
		t.Fatalf("draft = %q", app.settings.CaptureDraft())
	}
}

// TestCaptureParseLocalUsesLocalModules 覆盖 GAP-01 W4/W7：
// 离线本地解析按 local_modules 投影标记 moduleEnabled，停用时不入队。
func TestCaptureParseLocalUsesLocalModules(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()
	if err := app.db.UpsertLocalModule(ctx, "tasks", false, time.Now().UTC()); err != nil {
		t.Fatalf("UpsertLocalModule() error = %v", err)
	}

	raw, err := app.CaptureParse(ctx, "明天 19:00 交作业")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v", err)
	}
	parsed := raw.(capture.Result)
	if parsed.Source != "local" || parsed.ModuleEnabled || parsed.Complete {
		t.Fatalf("local parse should mark module disabled: %+v", parsed)
	}

	committed, err := app.CaptureCommit(ctx, "明天 19:00 交作业")
	if err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	body := committed.(map[string]any)
	if body["queued"] != false || body["draft"] != true {
		t.Fatalf("disabled module should keep draft: %+v", body)
	}
	if count, err := app.db.PendingCount(ctx); err != nil || count != 0 {
		t.Fatalf("PendingCount() = %d, err = %v", count, err)
	}
}

func TestCaptureParseFallsBackToLocal(t *testing.T) {
	app := newCaptureTestApp(t)

	result, err := app.CaptureParse(context.Background(), "明天 19:00 交作业 !高")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v", err)
	}
	parsed, ok := result.(capture.Result)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	if parsed.Source != "local" || !parsed.PendingConfirmation {
		t.Fatalf("local fallback not marked: %+v", parsed)
	}
	if !parsed.Complete {
		t.Fatalf("local complete task should be queueable: %+v", parsed)
	}
}

func TestCaptureParseUsesServer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "test-token", "owner": map[string]string{"timezone": "Asia/Shanghai"}})
		case "/api/capture/parse":
			if r.Header.Get("Authorization") != "Bearer test-token" {
				w.WriteHeader(http.StatusUnauthorized)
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

	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(server.URL+"/api", testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}

	result, err := app.CaptureParse(context.Background(), "明天 19:00 交作业 !高")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v", err)
	}
	parsed, ok := result.(capture.Result)
	if !ok {
		t.Fatalf("unexpected result type %T", result)
	}
	if parsed.Source != "server" || parsed.PendingConfirmation {
		t.Fatalf("server result not marked: %+v", parsed)
	}
	fields, ok := parsed.Fields.(capture.TaskFields)
	if !ok || fields.Title != "交作业" || fields.DueTime == nil || *fields.DueTime != "19:00" {
		t.Fatalf("unexpected fields: %+v", parsed.Fields)
	}
	if !parsed.Complete {
		t.Fatalf("server complete task should be queueable: %+v", parsed)
	}
}

func TestCaptureProjectAmbiguityResolvesByWorkspace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "test-token"})
		case "/api/capture/parse":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw":    "#课程 复习",
				"module": "tasks",
				"fields": map[string]any{"title": "复习", "priority": "none", "projectName": "课程"},
				"ambiguous": []any{map[string]any{
					"field": "projectName",
					"options": []any{
						map[string]string{"value": "ws-1", "label": "工作区A"},
						map[string]string{"value": "ws-2", "label": "工作区B"},
					},
				}},
				"missing":       []string{},
				"moduleEnabled": true,
			})
		case "/api/projects":
			if r.URL.Query().Get("workspaceId") != "ws-2" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{
				map[string]any{"id": "p-2", "workspaceId": "ws-2", "name": "课程", "version": 1},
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

	raw, err := app.CaptureParse(context.Background(), "#课程 复习")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v", err)
	}
	preview := raw.(capture.Result)
	if preview.Complete || len(preview.Ambiguous) == 0 {
		t.Fatalf("ambiguous project should not be complete: %+v", preview)
	}

	committed, err := app.CaptureCommit(context.Background(), "#课程 复习", capture.Selection{WorkspaceID: "ws-2"})
	if err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	body := committed.(map[string]any)
	if body["queued"] != true {
		t.Fatalf("commit should queue after workspace selection: %+v", body)
	}
	items, _, err := app.db.ListQueue(context.Background(), 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("queue items = %d, err = %v", len(items), err)
	}
	var payload capture.TaskCreatePayload
	if err := json.Unmarshal(items[0].Payload, &payload); err != nil {
		t.Fatalf("payload decode error = %v", err)
	}
	if payload.ProjectID == nil || *payload.ProjectID != "p-2" {
		t.Fatalf("payload projectId = %v, want p-2", payload.ProjectID)
	}
}

func TestResolveConflictKeepsLocalOrServer(t *testing.T) {
	ctx := context.Background()
	app := newCaptureTestApp(t)
	if err := app.db.UpsertLocalTask(ctx, localdb.LocalTask{TaskID: "t_1", Title: "任务", Version: int64Ptr(3)}); err != nil {
		t.Fatalf("UpsertLocalTask() error = %v", err)
	}
	enqueue := func() {
		version := int64(1)
		if _, err := app.db.Enqueue(ctx, localdb.Operation{
			BatchID: "batch-1", ClientOperationID: "op-" + time.Now().Format("150405.000000"),
			EntityType: "task", Action: "update", EntityID: "t_1",
			BaseVersion: &version, Origin: "windows_detail",
			Payload: json.RawMessage(`{"title":"本地"}`), State: localdb.StateConflict,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
	}

	enqueue()
	result, err := app.ResolveConflict(ctx, "task", "t_1", "local")
	if err != nil {
		t.Fatalf("ResolveConflict(local) error = %v", err)
	}
	if result.(map[string]any)["accepted"] != true {
		t.Fatalf("local resolution not accepted: %+v", result)
	}
	items, _, _ := app.db.ListQueue(ctx, 10, 0)
	if len(items) != 1 || items[0].State != localdb.StatePending || items[0].BaseVersion == nil || *items[0].BaseVersion != 3 {
		t.Fatalf("rebased queue row = %+v, want pending baseVersion 3", items)
	}

	if err := app.db.SetOperationState(ctx, items[0].ID, localdb.StateConflict, "VERSION_CONFLICT", "冲突", []byte("[]")); err != nil {
		t.Fatalf("SetOperationState() error = %v", err)
	}
	result, err = app.ResolveConflict(ctx, "task", "t_1", "server")
	if err != nil {
		t.Fatalf("ResolveConflict(server) error = %v", err)
	}
	if result.(map[string]any)["accepted"] != true {
		t.Fatalf("server resolution not accepted: %+v", result)
	}
	if count, _ := app.db.PendingCount(ctx); count != 0 {
		t.Fatalf("queue count = %d, want 0 after keeping server", count)
	}
}

func TestCaptureParseFallsBackWhenUnreachable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := server.URL
	server.Close()

	app := newCaptureTestApp(t)
	app.conn = connection.New()
	if err := app.SaveConnection(url, testPassword); err != nil {
		t.Fatalf("SaveConnection() error = %v", err)
	}

	result, err := app.CaptureParse(context.Background(), "买牛奶")
	if err != nil {
		t.Fatalf("CaptureParse() error = %v", err)
	}
	parsed := result.(capture.Result)
	if parsed.Source != "local" || !parsed.PendingConfirmation || !parsed.Complete {
		t.Fatalf("unreachable fallback not marked: %+v", parsed)
	}
}

func TestCaptureCommitWritesLocalTaskAndRevokesReminder(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	if _, err := app.CaptureCommit(ctx, "明天 19:00 交作业"); err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	tasks, err := app.db.ListLocalTasks(ctx, false)
	if err != nil {
		t.Fatalf("ListLocalTasks() error = %v", err)
	}
	if len(tasks) != 1 || tasks[0].Status != localdb.ReminderStatusActive {
		t.Fatalf("unexpected local tasks: %+v", tasks)
	}
	taskID := tasks[0].TaskID
	dueDate := time.Now().AddDate(0, 0, 1).Format("2006-01-02")
	dueAt, err := time.ParseInLocation("2006-01-02 15:04", dueDate+" 19:00", time.Local)
	if err != nil {
		t.Fatalf("parse due time error = %v", err)
	}
	candidates, err := app.db.DueReminderCandidates(ctx, dueAt.Add(-time.Hour), dueAt.Add(time.Hour))
	if err != nil || len(candidates) != 1 {
		t.Fatalf("reminder candidates = %d, err=%v", len(candidates), err)
	}

	if _, err := app.SetLocalTaskStatus(ctx, taskID, localdb.ReminderStatusCompleted); err != nil {
		t.Fatalf("SetLocalTaskStatus(completed) error = %v", err)
	}
	candidates, err = app.db.DueReminderCandidates(ctx, dueAt.Add(-time.Hour), dueAt.Add(time.Hour))
	if err != nil || len(candidates) != 0 {
		t.Fatalf("completed task should not remind: candidates=%d, err=%v", len(candidates), err)
	}
	tasks, err = app.db.ListLocalTasks(ctx, false)
	if err != nil || len(tasks) != 1 || tasks[0].Status != localdb.ReminderStatusCompleted {
		t.Fatalf("local task not completed: %+v, err=%v", tasks, err)
	}
	if tasks[0].CompletedAt == nil {
		t.Fatal("completed task should record completedAt")
	}
	queue, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(queue) != 2 {
		t.Fatalf("completion should queue create+update, got %d err=%v", len(queue), err)
	}
	var statusOp *localdb.Operation
	for index := range queue {
		if queue[index].Action == "update" {
			statusOp = &queue[index]
		}
	}
	if statusOp == nil || statusOp.EntityID != taskID {
		t.Fatalf("status update should follow create on temp id: %+v", queue)
	}
	var updatePayload capture.TaskUpdatePayload
	if err := json.Unmarshal(statusOp.Payload, &updatePayload); err != nil {
		t.Fatalf("status payload decode error = %v", err)
	}
	if updatePayload.Status != "completed" || updatePayload.CompletedAt == nil {
		t.Fatalf("unexpected status payload: %+v", updatePayload)
	}

	if _, err := app.SetLocalTaskStatus(ctx, taskID, localdb.ReminderStatusDeleted); err != nil {
		t.Fatalf("SetLocalTaskStatus(deleted) error = %v", err)
	}
	tasks, err = app.db.ListLocalTasks(ctx, false)
	if err != nil || len(tasks) != 0 {
		t.Fatalf("deleted task should be hidden: %+v, err=%v", tasks, err)
	}
	if count, _ := app.db.PendingCount(ctx); count != 0 {
		t.Fatalf("deleting an unsynced task should drop queued create/update, got %d", count)
	}
}

func TestTaskCompletionAndRestoreQueueFullUpdate(t *testing.T) {
	ctx := context.Background()
	app := newCaptureTestApp(t)
	version := int64(5)
	seriesID := "series-1"
	notes := "错题本"
	projectID := "p-1"
	dueDate := "2026-12-01"
	if err := app.db.UpsertLocalTask(ctx, localdb.LocalTask{
		TaskID: "t_1", Title: "复习", DueDate: dueDate, DueTime: "19:00",
		Priority: "high", ProjectID: &projectID, Notes: &notes,
		RecurrenceRule: "daily", SeriesID: &seriesID, Version: &version,
	}); err != nil {
		t.Fatalf("UpsertLocalTask() error = %v", err)
	}

	if _, err := app.SetLocalTaskStatus(ctx, "t_1", localdb.ReminderStatusCompleted); err != nil {
		t.Fatalf("complete error = %v", err)
	}
	queue, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(queue) != 1 {
		t.Fatalf("queue = %d, err = %v", len(queue), err)
	}
	if queue[0].Action != "update" || queue[0].EntityID != "t_1" || queue[0].BaseVersion == nil || *queue[0].BaseVersion != 5 {
		t.Fatalf("unexpected completion op: %+v", queue[0])
	}
	var completed capture.TaskUpdatePayload
	if err := json.Unmarshal(queue[0].Payload, &completed); err != nil {
		t.Fatalf("payload decode error = %v", err)
	}
	if completed.Status != "completed" || completed.CompletedAt == nil {
		t.Fatalf("completion payload = %+v", completed)
	}
	if completed.RecurrenceRule != "daily" || completed.SeriesID == nil || *completed.SeriesID != "series-1" {
		t.Fatalf("completion must preserve recurrence fields: %+v", completed)
	}
	if completed.ProjectID == nil || *completed.ProjectID != "p-1" || completed.Notes == nil || *completed.Notes != "错题本" {
		t.Fatalf("completion must preserve project/notes: %+v", completed)
	}
	if completed.DueDate == nil || *completed.DueDate != dueDate {
		t.Fatalf("completion must preserve dueDate: %+v", completed)
	}

	if _, err := app.SetLocalTaskStatus(ctx, "t_1", localdb.ReminderStatusActive); err != nil {
		t.Fatalf("restore error = %v", err)
	}
	queue, _, err = app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(queue) != 2 {
		t.Fatalf("restore queue = %d, err = %v", len(queue), err)
	}
	var restored capture.TaskUpdatePayload
	if err := json.Unmarshal(queue[1].Payload, &restored); err != nil {
		t.Fatalf("restore payload decode error = %v", err)
	}
	if restored.Status != "active" || restored.CompletedAt != nil {
		t.Fatalf("restore payload = %+v", restored)
	}
	for _, op := range queue {
		if op.Action == "create" {
			t.Fatalf("completion/restore must not queue a next-occurrence create: %+v", op)
		}
	}
	task, err := app.db.GetLocalTask(ctx, "t_1")
	if err != nil || task.Status != localdb.ReminderStatusActive || task.CompletedAt != nil {
		t.Fatalf("local task after restore = %+v, err = %v", task, err)
	}
}

func TestCaptureCommitBlocksDisabledModule(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "test-token"})
		case "/api/capture/parse":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw":           "买牛奶",
				"module":        "tasks",
				"fields":        map[string]any{"title": "买牛奶", "dueDate": nil, "dueTime": nil, "priority": nil, "projectName": nil},
				"missing":       []string{},
				"ambiguous":     []any{},
				"moduleEnabled": false,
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

	result, err := app.CaptureCommit(context.Background(), "买牛奶")
	if err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	payload, ok := result.(map[string]any)
	if !ok || payload["queued"] != false || payload["draft"] != true {
		t.Fatalf("disabled module should keep draft: %+v", result)
	}
}

// TestSyncStateLastErrorCarriesAt 覆盖 D-7 §2.3：syncState.lastError 必须带 at。
// 普通同步失败与认证暂停导致的失败项都落在同一条失败队列行路径上。
func TestSyncStateLastErrorCarriesAt(t *testing.T) {
	cases := []struct {
		name    string
		code    string
		message string
	}{
		{name: "普通同步失败", code: "REJECTED", message: "服务端拒绝该操作"},
		{name: "认证暂停导致的失败项", code: connection.CodeInvalidPassword, message: "访问密码不正确"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := newCaptureTestApp(t)
			ctx := context.Background()

			if _, err := app.CaptureCommit(ctx, "买牛奶"); err != nil {
				t.Fatalf("CaptureCommit() error = %v", err)
			}
			items, _, err := app.db.ListQueue(ctx, 10, 0)
			if err != nil || len(items) != 1 {
				t.Fatalf("ListQueue() = %d, err=%v", len(items), err)
			}
			before := time.Now().UTC()
			if err := app.db.SetOperationState(ctx, items[0].ID, localdb.StateFailed, tc.code, tc.message, nil); err != nil {
				t.Fatalf("SetOperationState() error = %v", err)
			}

			state, err := app.SyncState(ctx)
			if err != nil {
				t.Fatalf("SyncState() error = %v", err)
			}
			if state["state"] != "failed" {
				t.Fatalf("state = %v, want failed", state["state"])
			}
			lastError, ok := state["lastError"].(map[string]any)
			if !ok {
				t.Fatalf("lastError = %#v, want object", state["lastError"])
			}
			if lastError["code"] != tc.code || lastError["message"] != tc.message {
				t.Fatalf("lastError = %+v, want %s/%s", lastError, tc.code, tc.message)
			}
			at, ok := lastError["at"].(string)
			if !ok || at == "" {
				t.Fatalf("lastError.at = %#v, want ISO 8601 timestamp", lastError["at"])
			}
			parsed, err := time.Parse(time.RFC3339Nano, at)
			if err != nil {
				t.Fatalf("lastError.at = %q, want RFC3339: %v", at, err)
			}
			if parsed.Before(before.Add(-time.Minute)) || parsed.After(time.Now().UTC().Add(time.Minute)) {
				t.Fatalf("lastError.at = %v, want the failure time around %v", parsed, before)
			}
		})
	}
}

func TestRetryFailedResetsLocalQueue(t *testing.T) {
	app := newCaptureTestApp(t)
	ctx := context.Background()

	if _, err := app.CaptureCommit(ctx, "买牛奶"); err != nil {
		t.Fatalf("CaptureCommit() error = %v", err)
	}
	items, _, err := app.db.ListQueue(ctx, 10, 0)
	if err != nil || len(items) != 1 {
		t.Fatalf("ListQueue() = %d, err=%v", len(items), err)
	}
	if err := app.db.SetOperationState(ctx, items[0].ID, localdb.StateFailed, "REJECTED", "bad", nil); err != nil {
		t.Fatalf("SetOperationState() error = %v", err)
	}
	retried, running, err := app.RetryFailed(ctx)
	if err != nil || running || retried != 1 {
		t.Fatalf("RetryFailed() = %d, running=%v, err=%v", retried, running, err)
	}
	items, _, err = app.db.ListQueue(ctx, 10, 0)
	if err != nil || items[0].State != localdb.StatePending {
		t.Fatalf("queue state = %+v, err=%v", items[0], err)
	}
}
