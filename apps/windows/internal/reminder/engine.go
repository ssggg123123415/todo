// Package reminder 实现 FR-05 的本地提醒调度：到期提醒、7 天错过回溯、去重与撤销。
// 提醒状态只存 Windows 本地，不参与 /sync 推送。
package reminder

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"todo/windows/internal/localdb"
	"todo/windows/internal/messages"
)

const (
	// MissedWindow 是启动或唤醒后回溯的最大窗口（PRD FR-05）。
	MissedWindow = 7 * 24 * time.Hour
	// DefaultInterval 是运行时检查间隔。
	DefaultInterval = 15 * time.Second
	// tickSlack 超过该延迟视为休眠恢复，走“错过的任务”合并提醒。
	tickSlack = 2 * time.Minute
)

// Store 是提醒调度需要的最小本地存储接口。
type Store interface {
	DueReminderCandidates(ctx context.Context, from, to time.Time) ([]localdb.ReminderTask, error)
	MarkReminderFired(ctx context.Context, task localdb.ReminderTask, kind string) error
	// ModuleEnabled 返回模块开关；known=false 表示本地尚无该模块状态（视为启用）。
	ModuleEnabled(ctx context.Context, module string) (enabled bool, known bool, err error)
}

// Notifier 是系统通知适配器。
type Notifier interface {
	Available() bool
	Notify(title, text, route string) error
}

// Status 是提醒组件状态，用于设置页展示。
type Status struct {
	Available bool
	LastCheck time.Time
	LastError string
}

// Engine 是提醒调度器。
type Engine struct {
	store    Store
	notifier Notifier
	logger   *slog.Logger
	interval time.Duration
	now      func() time.Time

	mu        sync.Mutex
	lastCheck time.Time
	lastError string
	cancel    context.CancelFunc
	done      chan struct{}
}

// New 创建提醒引擎。
func New(store Store, notifier Notifier, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		store:    store,
		notifier: notifier,
		logger:   logger,
		interval: DefaultInterval,
		now:      time.Now,
		done:     make(chan struct{}),
	}
}

// SetInterval 用于测试缩短检查间隔。
func (e *Engine) SetInterval(interval time.Duration) {
	if interval > 0 {
		e.interval = interval
	}
}

// SetClock 用于测试注入时钟。
func (e *Engine) SetClock(now func() time.Time) {
	if now != nil {
		e.now = now
	}
}

// Start 启动后台调度；首次检查按“启动回溯”处理。
func (e *Engine) Start(ctx context.Context) {
	child, cancel := context.WithCancel(ctx)
	e.mu.Lock()
	e.cancel = cancel
	e.mu.Unlock()

	go func() {
		defer close(e.done)
		if err := e.Check(child, true); err != nil {
			e.logger.Warn("reminder startup check failed", "err", err)
		}
		ticker := time.NewTicker(e.interval)
		defer ticker.Stop()
		for {
			select {
			case <-child.Done():
				return
			case <-ticker.C:
				if err := e.Check(child, false); err != nil {
					e.logger.Warn("reminder check failed", "err", err)
				}
			}
		}
	}()
}

// Stop 停止后台调度。
func (e *Engine) Stop() {
	e.mu.Lock()
	cancel := e.cancel
	e.cancel = nil
	e.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
	}
}

// Status 返回提醒组件状态。
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return Status{
		Available: e.notifier != nil && e.notifier.Available(),
		LastCheck: e.lastCheck,
		LastError: e.lastError,
	}
}

// Check 执行一次提醒检查。startup 为 true 时，过去 7 天未提醒的任务合并为一条“错过”提醒。
func (e *Engine) Check(ctx context.Context, startup bool) error {
	now := e.now().UTC()
	e.mu.Lock()
	previous := e.lastCheck
	e.lastCheck = now
	e.mu.Unlock()

	catchUp := startup || (!previous.IsZero() && now.Sub(previous) > tickSlack)
	tasks, err := e.store.DueReminderCandidates(ctx, now.Add(-MissedWindow), now)
	if err != nil {
		e.setError(err)
		return err
	}

	// AC-FR09-16：任务模块停用期间不弹提醒，也不在重新启用后补弹；
	// 到期的候选静默标记为 skipped，重新启用后按后续到期规则继续。
	enabled, known, err := e.store.ModuleEnabled(ctx, "tasks")
	if err != nil {
		e.setError(err)
		return err
	}
	if known && !enabled {
		for _, task := range tasks {
			if markErr := e.store.MarkReminderFired(ctx, task, "skipped"); markErr != nil {
				e.logger.Warn("mark skipped reminder failed", "taskId", task.TaskID, "err", markErr)
			}
		}
		if len(tasks) > 0 {
			e.logger.Info("tasks module disabled; skipped reminders", "count", len(tasks))
		}
		e.setError(nil)
		return nil
	}

	if len(tasks) == 0 {
		e.setError(nil)
		return nil
	}
	if e.notifier == nil || !e.notifier.Available() {
		err := fmt.Errorf("系统通知不可用")
		e.setError(err)
		return err
	}

	var missed []localdb.ReminderTask
	var due []localdb.ReminderTask
	for _, task := range tasks {
		if catchUp || now.Sub(task.DueAt) > tickSlack {
			missed = append(missed, task)
			continue
		}
		due = append(due, task)
	}

	if len(missed) > 0 {
		if err := e.notifyMissed(ctx, missed); err != nil {
			e.setError(err)
			return err
		}
	}
	if len(due) > 0 {
		if err := e.notifyDue(ctx, due); err != nil {
			e.setError(err)
			return err
		}
	}
	e.setError(nil)
	return nil
}

func (e *Engine) notifyMissed(ctx context.Context, tasks []localdb.ReminderTask) error {
	title := messages.Text(messages.ReminderMissed, len(tasks))
	text := messages.Text(messages.ReminderMissedTxt)
	if err := e.notifier.Notify(title, text, "/today"); err != nil {
		return err
	}
	for _, task := range tasks {
		if err := e.store.MarkReminderFired(ctx, task, "missed"); err != nil {
			e.logger.Warn("mark missed reminder failed", "taskId", task.TaskID, "err", err)
		}
	}
	e.logger.Info("missed reminder shown", "count", len(tasks))
	return nil
}

func (e *Engine) notifyDue(ctx context.Context, tasks []localdb.ReminderTask) error {
	groups := make(map[string][]localdb.ReminderTask)
	keys := make([]string, 0, len(tasks))
	for _, task := range tasks {
		key := task.DueAt.UTC().Format("2006-01-02T15:04")
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], task)
	}
	sort.Strings(keys)

	for _, key := range keys {
		group := groups[key]
		var title, text string
		if len(group) == 1 {
			title = messages.Text(messages.ReminderDueTitle)
			text = messages.Text(messages.ReminderDueText, group[0].Title)
		} else {
			title = messages.Text(messages.ReminderGroup, len(group))
			titles := make([]string, 0, 3)
			for index, task := range group {
				if index >= 3 {
					break
				}
				titles = append(titles, task.Title)
			}
			text = strings.Join(titles, "、")
			if len(group) > len(titles) {
				text += "…"
			}
		}
		if err := e.notifier.Notify(title, text, "/today"); err != nil {
			return err
		}
		for _, task := range group {
			if err := e.store.MarkReminderFired(ctx, task, "due"); err != nil {
				e.logger.Warn("mark due reminder failed", "taskId", task.TaskID, "err", err)
			}
		}
		e.logger.Info("due reminder shown", "count", len(group), "minute", key)
	}
	return nil
}

func (e *Engine) setError(err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.lastError = ""
		return
	}
	e.lastError = err.Error()
}
