package reminder

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"todo/windows/internal/localdb"
)

type fakeNotifier struct {
	available bool
	calls     []notification
}

type notification struct {
	title string
	text  string
	route string
}

func (f *fakeNotifier) Available() bool { return f.available }

func (f *fakeNotifier) Notify(title, text, route string) error {
	f.calls = append(f.calls, notification{title: title, text: text, route: route})
	return nil
}

func openTestDB(t *testing.T) *localdb.DB {
	t.Helper()
	db, err := localdb.Open(filepath.Join(t.TempDir(), "local.db"))
	if err != nil {
		t.Fatalf("localdb.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func newEngine(db *localdb.DB, notifier *fakeNotifier, clock *time.Time) *Engine {
	engine := New(db, notifier, slog.New(slog.NewTextHandler(io.Discard, nil)))
	engine.SetClock(func() time.Time { return *clock })
	return engine
}

func TestDueReminderFiresOnceAndRestartDoesNotRepeat(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	due := base.Add(30 * time.Second)
	if err := db.UpsertReminderTask(ctx, localdb.ReminderTask{
		TaskID: "task-1", Title: "交作业", DueAt: due,
	}); err != nil {
		t.Fatalf("UpsertReminderTask() error = %v", err)
	}

	clock := base
	notifier := &fakeNotifier{available: true}
	engine := newEngine(db, notifier, &clock)
	if err := engine.Check(ctx, false); err != nil {
		t.Fatalf("first Check() error = %v", err)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("future task should not notify: %+v", notifier.calls)
	}

	clock = due.Add(5 * time.Second)
	if err := engine.Check(ctx, false); err != nil {
		t.Fatalf("due Check() error = %v", err)
	}
	if len(notifier.calls) != 1 {
		t.Fatalf("expected one notification, got %+v", notifier.calls)
	}
	if notifier.calls[0].title != "任务到期" || notifier.calls[0].text != "交作业" {
		t.Fatalf("unexpected notification: %+v", notifier.calls[0])
	}
	if err := engine.Check(ctx, false); err != nil {
		t.Fatalf("repeat Check() error = %v", err)
	}
	if len(notifier.calls) != 1 {
		t.Fatalf("reminder repeated: %+v", notifier.calls)
	}

	// 模拟重启：新引擎共享同一本地库，不应再次提醒。
	restarted := newEngine(db, notifier, &clock)
	if err := restarted.Check(ctx, true); err != nil {
		t.Fatalf("restart Check() error = %v", err)
	}
	if len(notifier.calls) != 1 {
		t.Fatalf("restart repeated reminder: %+v", notifier.calls)
	}
}

func TestStartupBackfillsOnlySevenDayWindow(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)

	tasks := []localdb.ReminderTask{
		{TaskID: "missed", Title: "窗口内", DueAt: now.Add(-1 * time.Hour)},
		{TaskID: "old", Title: "超过七天", DueAt: now.Add(-8 * 24 * time.Hour)},
		{TaskID: "completed", Title: "已完成", DueAt: now.Add(-2 * time.Hour)},
		{TaskID: "deleted", Title: "已删除", DueAt: now.Add(-3 * time.Hour)},
	}
	for _, task := range tasks {
		if err := db.UpsertReminderTask(ctx, task); err != nil {
			t.Fatalf("UpsertReminderTask() error = %v", err)
		}
	}
	if err := db.SetReminderTaskStatus(ctx, "completed", localdb.ReminderStatusCompleted); err != nil {
		t.Fatalf("SetReminderTaskStatus() error = %v", err)
	}
	if err := db.SetReminderTaskStatus(ctx, "deleted", localdb.ReminderStatusDeleted); err != nil {
		t.Fatalf("SetReminderTaskStatus() error = %v", err)
	}

	clock := now
	notifier := &fakeNotifier{available: true}
	engine := newEngine(db, notifier, &clock)
	if err := engine.Check(ctx, true); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if len(notifier.calls) != 1 {
		t.Fatalf("expected one grouped missed notification, got %+v", notifier.calls)
	}
	if notifier.calls[0].title != "1 个错过的任务" || notifier.calls[0].route != "/today" {
		t.Fatalf("unexpected missed notification: %+v", notifier.calls[0])
	}
	count, err := db.MissedReminderCount(ctx, now.Add(-MissedWindow))
	if err != nil || count != 1 {
		t.Fatalf("MissedReminderCount() = %d, err=%v", count, err)
	}
}

func TestSameMinuteTasksAreGrouped(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	due := base.Add(30 * time.Second)
	for _, task := range []localdb.ReminderTask{
		{TaskID: "a", Title: "任务 A", DueAt: due},
		{TaskID: "b", Title: "任务 B", DueAt: due.Add(2 * time.Second)},
		{TaskID: "c", Title: "任务 C", DueAt: due.Add(4 * time.Second)},
	} {
		if err := db.UpsertReminderTask(ctx, task); err != nil {
			t.Fatalf("UpsertReminderTask() error = %v", err)
		}
	}

	clock := due.Add(-10 * time.Second)
	notifier := &fakeNotifier{available: true}
	engine := newEngine(db, notifier, &clock)
	if err := engine.Check(ctx, false); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	clock = due.Add(6 * time.Second)
	if err := engine.Check(ctx, false); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if len(notifier.calls) != 1 {
		t.Fatalf("expected one grouped due notification, got %+v", notifier.calls)
	}
	if notifier.calls[0].title != "3 个任务到期" {
		t.Fatalf("unexpected group title: %+v", notifier.calls[0])
	}
}

func TestCompletedOrDeletedTasksDoNotNotify(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	if err := db.UpsertReminderTask(ctx, localdb.ReminderTask{
		TaskID: "task-1", Title: "会被完成", DueAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("UpsertReminderTask() error = %v", err)
	}
	if err := db.SetReminderTaskStatus(ctx, "task-1", localdb.ReminderStatusCompleted); err != nil {
		t.Fatalf("SetReminderTaskStatus() error = %v", err)
	}

	clock := now
	notifier := &fakeNotifier{available: true}
	engine := newEngine(db, notifier, &clock)
	if err := engine.Check(ctx, true); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("completed task should not notify: %+v", notifier.calls)
	}

	if err := db.SetReminderTaskStatus(ctx, "task-1", localdb.ReminderStatusDeleted); err != nil {
		t.Fatalf("SetReminderTaskStatus(deleted) error = %v", err)
	}
	if err := engine.Check(ctx, true); err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("deleted task should not notify: %+v", notifier.calls)
	}
}

func TestTasksModuleDisabledSkipsAndDoesNotBackfill(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	if err := db.UpsertReminderTask(ctx, localdb.ReminderTask{
		TaskID: "task-1", Title: "停用期间到期", DueAt: now.Add(-time.Minute),
	}); err != nil {
		t.Fatalf("UpsertReminderTask() error = %v", err)
	}
	if err := db.UpsertLocalModule(ctx, "tasks", false, now); err != nil {
		t.Fatalf("UpsertLocalModule() error = %v", err)
	}

	clock := now
	notifier := &fakeNotifier{available: true}
	engine := newEngine(db, notifier, &clock)
	if err := engine.Check(ctx, true); err != nil {
		t.Fatalf("disabled Check() error = %v", err)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("disabled module should not notify: %+v", notifier.calls)
	}

	// 重新启用后不补弹停用期间已到期的项。
	if err := db.UpsertLocalModule(ctx, "tasks", true, now.Add(time.Minute)); err != nil {
		t.Fatalf("UpsertLocalModule(enabled) error = %v", err)
	}
	clock = now.Add(2 * time.Minute)
	if err := newEngine(db, notifier, &clock).Check(ctx, true); err != nil {
		t.Fatalf("re-enabled Check() error = %v", err)
	}
	if len(notifier.calls) != 0 {
		t.Fatalf("re-enabled module should not backfill: %+v", notifier.calls)
	}
}
