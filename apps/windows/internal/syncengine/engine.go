// Package syncengine 实现 D-4 v1.3 的 Windows 客户端同步引擎：
// 队列推送循环、独立拉取游标、墓碑处理、syncEpoch 重置与离线状态驱动。
package syncengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"todo/windows/internal/authguard"
	"todo/windows/internal/connection"
	"todo/windows/internal/localdb"
)

// 引擎状态；offline 单独用 Offline 布尔值表达，避免与六态混用。
const (
	StateIdle    = "idle"
	StateSyncing = "syncing"
	StateOffline = "offline"
	StateError   = "error"
)

const (
	batchLimit      = 100
	pullLimit       = 200
	fetchLimit      = 500
	defaultInterval = 20 * time.Second
)

var backoffSteps = []time.Duration{time.Second, 5 * time.Second, 30 * time.Second}

// Status 是引擎对外暴露的连通性与最近结果。
type Status struct {
	State        string     `json:"state"`
	Offline      bool       `json:"offline"`
	LastError    string     `json:"lastError,omitempty"`
	LastSyncedAt *time.Time `json:"lastSyncedAt,omitempty"`
	AuthError    *AuthError `json:"authError,omitempty"`
}

// AuthError 是后台自动认证暂停的对外快照：
// invalid_password 表示凭据错误，account_locked 表示服务端锁定并提供可重试时间。
type AuthError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Source  string `json:"source,omitempty"`
	RetryAt string `json:"retryAt,omitempty"`
}

// TokenStore 负责设备会话令牌的持久化；绑定后必须复用。
type TokenStore interface {
	Load() (string, error)
	Save(token string) error
	Delete() error
}

// Options 是引擎依赖。
type Options struct {
	DB         *localdb.DB
	Client     *connection.Client
	ServerURL  func() string
	Password   func() (string, error)
	DeviceKey  string
	DeviceName string
	TokenStore TokenStore
	Logger     *slog.Logger
	Interval   time.Duration
	Location   *time.Location
	OnChange   func(Status)
	// Guard 记录后台认证暂停；收到凭据错误或锁定后同一凭据版本不再自动登录。
	Guard *authguard.Guard
	// DeviceUnbound 报告本机是否处于已确认解绑状态；为 true 时不得自动登录/绑定。
	DeviceUnbound func() bool
}

// Engine 是单例同步引擎；同一时间只允许一个同步周期。
type Engine struct {
	opts     Options
	logger   *slog.Logger
	interval time.Duration

	mu     sync.Mutex
	status Status

	runMu   sync.Mutex
	wake    chan struct{}
	stop    chan struct{}
	stopOne sync.Once
	attempt int
	now     func() time.Time

	pauseMu sync.Mutex
	paused  bool
}

// errSyncPaused 表示同步已被显式暂停；调用方不得把它当作网络或服务端故障上报。
var errSyncPaused = errors.New("同步已暂停")

// New 创建同步引擎。
func New(opts Options) *Engine {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	interval := opts.Interval
	if interval <= 0 {
		interval = defaultInterval
	}
	return &Engine{
		opts:     opts,
		logger:   logger,
		interval: interval,
		wake:     make(chan struct{}, 1),
		stop:     make(chan struct{}),
		now:      time.Now,
	}
}

// Start 启动后台循环；ctx 取消或 Stop 后退出。
func (e *Engine) Start(ctx context.Context) {
	if _, err := e.opts.DB.ResetSubmitting(ctx); err != nil {
		e.logger.Warn("reset submitting queue failed", "err", err)
	}
	go e.loop(ctx)
}

// Stop 停止后台循环。
func (e *Engine) Stop() {
	e.stopOne.Do(func() { close(e.stop) })
}

// Wake 立即触发一次同步（非阻塞）。
func (e *Engine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

// Pause 暂停同步周期与 401 自动重登/重绑；不动本地队列与草稿。
// 用于确认解绑前后：解绑会吊销设备会话，若不暂停，下一次 401 会立即重新登录并绑定回来。
func (e *Engine) Pause() {
	e.pauseMu.Lock()
	defer e.pauseMu.Unlock()
	e.paused = true
}

// Resume 恢复同步；用户显式重新绑定或确认解绑失败时调用。
func (e *Engine) Resume() {
	e.pauseMu.Lock()
	defer e.pauseMu.Unlock()
	e.paused = false
}

// Paused 报告进程内是否处于显式暂停。
func (e *Engine) Paused() bool {
	e.pauseMu.Lock()
	defer e.pauseMu.Unlock()
	return e.paused
}

// suspended 统一判定“不得自动登录/绑定”：显式暂停或已持久化解绑态。
func (e *Engine) suspended() bool {
	if e.Paused() {
		return true
	}
	return e.opts.DeviceUnbound != nil && e.opts.DeviceUnbound()
}

// Status 返回当前状态副本。
func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.status
}

// Offline 报告最近一次同步是否因不可达/5xx 处于离线。
func (e *Engine) Offline() bool {
	return e.Status().Offline
}

func (e *Engine) loop(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.stop:
			return
		case <-e.wake:
		case <-timer.C:
		}

		err := e.SyncNow(ctx)
		wait := e.interval
		if err != nil {
			e.attempt++
			index := e.attempt - 1
			if index >= len(backoffSteps) {
				index = len(backoffSteps) - 1
			}
			wait = backoffSteps[index]
		} else {
			e.attempt = 0
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
	}
}

// SyncNow 执行一个完整同步周期：推送队列后拉取增量；推送与拉取不并行。
func (e *Engine) SyncNow(ctx context.Context) error {
	e.runMu.Lock()
	defer e.runMu.Unlock()

	// 确认解绑前后与已解绑态一律不发起同步：避免 401 自动重登把设备重新绑回去。
	if e.suspended() {
		e.setStatus(Status{State: StateIdle})
		return nil
	}

	serverURL := strings.TrimSpace(e.opts.ServerURL())
	if serverURL == "" {
		e.setStatus(Status{State: StateIdle})
		return nil
	}
	password, err := e.opts.Password()
	if err != nil || strings.TrimSpace(password) == "" {
		e.setStatus(Status{State: StateIdle, LastError: "尚未配置访问密码"})
		return nil
	}

	e.setStatus(Status{State: StateSyncing})
	token, err := e.ensureSession(ctx, serverURL, password)
	if err != nil {
		if errors.Is(err, errSyncPaused) {
			e.setStatus(Status{State: StateIdle})
			return nil
		}
		e.reportError(serverURL, err)
		return err
	}
	if err := e.pushPending(ctx, serverURL, password, &token); err != nil {
		if errors.Is(err, errSyncPaused) {
			e.setStatus(Status{State: StateIdle})
			return nil
		}
		e.reportError(serverURL, err)
		return err
	}
	if err := e.pullChanges(ctx, serverURL, password, &token); err != nil {
		if errors.Is(err, errSyncPaused) {
			e.setStatus(Status{State: StateIdle})
			return nil
		}
		e.reportError(serverURL, err)
		return err
	}

	meta, err := e.opts.DB.Meta(ctx)
	if err != nil {
		e.reportError(serverURL, err)
		return err
	}
	e.setStatus(Status{State: StateIdle, LastSyncedAt: meta.LastSyncedAt})
	return nil
}

func (e *Engine) setStatus(status Status) {
	e.mu.Lock()
	changed := !statusEqual(e.status, status)
	e.status = status
	callback := e.opts.OnChange
	e.mu.Unlock()
	if changed && callback != nil {
		callback(status)
	}
}

// statusEqual 按值比较状态，避免每次周期都因新指针触发 OnChange 与模块重载。
func statusEqual(a, b Status) bool {
	if a.State != b.State || a.Offline != b.Offline || a.LastError != b.LastError {
		return false
	}
	if (a.LastSyncedAt == nil) != (b.LastSyncedAt == nil) {
		return false
	}
	if a.LastSyncedAt != nil && !a.LastSyncedAt.Equal(*b.LastSyncedAt) {
		return false
	}
	if (a.AuthError == nil) != (b.AuthError == nil) {
		return false
	}
	if a.AuthError != nil && *a.AuthError != *b.AuthError {
		return false
	}
	return true
}

func (e *Engine) reportError(serverURL string, err error) {
	connErr := connection.AsError(err)
	status := Status{State: StateError, LastError: connErr.Message}
	switch connErr.Code {
	case connection.CodeUnreachable, connection.CodeServerError:
		status.State = StateOffline
		status.Offline = true
	}
	if pause := e.opts.Guard.Pause(serverURL); pause != nil {
		status.AuthError = authErrorFrom(pause)
		status.LastError = pause.Message
	}
	e.setStatus(status)
}

func authErrorFrom(pause *authguard.Pause) *AuthError {
	if pause == nil {
		return nil
	}
	result := &AuthError{Code: pause.Code, Message: pause.Message, Source: pause.Source}
	if !pause.Until.IsZero() {
		result.RetryAt = pause.Until.UTC().Format(time.RFC3339)
	}
	return result
}

func (e *Engine) location() *time.Location {
	if e.opts.Location != nil {
		return e.opts.Location
	}
	return time.UTC
}

/* ---------- 设备会话 ---------- */

func (e *Engine) ensureSession(ctx context.Context, serverURL, password string) (string, error) {
	if e.suspended() {
		return "", errSyncPaused
	}
	if e.opts.TokenStore != nil {
		token, err := e.opts.TokenStore.Load()
		if err == nil && strings.TrimSpace(token) != "" {
			device, deviceErr := e.opts.Client.GetDevice(ctx, serverURL, token)
			if deviceErr == nil {
				if device != nil {
					return token, nil
				}
				// 会话仍有效但设备已被解绑，尝试重新绑定同一会话。
				return e.bindSession(ctx, serverURL, token)
			}
			if connection.AsError(deviceErr).Code != connection.CodeUnauthorized {
				return "", deviceErr
			}
			_ = e.opts.TokenStore.Delete()
		}
	}

	// 服务端尚未初始化时 /auth/login 一律 401，据此登记的 invalid_password 暂停不成立：
	// 旧版本遗留的这类暂停在这里按 /bootstrap 的实际状态自动解除，不需要用户手动重试。
	e.dropUninitializedPause(ctx, serverURL)

	// 首次认证同样受凭据暂停约束：错误密码或锁定后不再自动消耗服务端失败次数。
	if pause := e.opts.Guard.Check(serverURL, "sync.login"); pause != nil {
		return "", authPauseError(pause, e.now())
	}
	token, err := e.opts.Client.Login(ctx, serverURL, password)
	if err != nil {
		e.noteAuthFailure(serverURL, "sync.login", err)
		return "", err
	}
	e.opts.Guard.Succeeded(serverURL, "sync.login")
	return e.bindSession(ctx, serverURL, token)
}

func (e *Engine) bindSession(ctx context.Context, serverURL, token string) (string, error) {
	displayName := strings.TrimSpace(e.opts.DeviceName)
	if displayName == "" {
		displayName = "Windows 客户端"
	}
	if _, err := e.opts.Client.BindDevice(ctx, serverURL, token, e.opts.DeviceKey, displayName); err != nil {
		connErr := connection.AsError(err)
		if connErr.Code == connection.CodeDeviceAlreadyBound {
			return "", &connection.Error{
				Code:    connection.CodeDeviceAlreadyBound,
				Message: "设备已被其他客户端绑定；请在 Web 端解绑后重新连接",
				Err:     err,
			}
		}
		return "", err
	}
	if e.opts.TokenStore != nil {
		if err := e.opts.TokenStore.Save(token); err != nil {
			e.logger.Warn("save device token failed", "err", err)
		}
	}
	return token, nil
}

// refreshSession 处理 401：丢弃旧令牌，重新登录并绑定。
// 拉取或推送中的会话刷新同样受凭据暂停约束，锁定等待期间不叠加登录请求。
func (e *Engine) refreshSession(ctx context.Context, serverURL, password string) (string, error) {
	// 401 自动重登/重绑必须服从暂停与已解绑态，否则确认解绑会被立即撤销（GAP-03 同键重绑 201）。
	if e.suspended() {
		return "", errSyncPaused
	}
	if e.opts.TokenStore != nil {
		_ = e.opts.TokenStore.Delete()
	}
	if pause := e.opts.Guard.Check(serverURL, "sync.refresh"); pause != nil {
		return "", authPauseError(pause, e.now())
	}
	token, err := e.opts.Client.Login(ctx, serverURL, password)
	if err != nil {
		e.noteAuthFailure(serverURL, "sync.refresh", err)
		return "", err
	}
	e.opts.Guard.Succeeded(serverURL, "sync.refresh")
	return e.bindSession(ctx, serverURL, token)
}

// noteAuthFailure 只在凭据错误或账号锁定时记录暂停，网络类失败仍走原有退避。
func (e *Engine) noteAuthFailure(serverURL, source string, err error) {
	connErr := connection.AsError(err)
	switch connErr.Code {
	case connection.CodeInvalidPassword, connection.CodeAccountLocked:
		e.opts.Guard.Failed(serverURL, source, connErr.Code, connErr.Message, connErr.RetryAfterSeconds)
	}
}

// dropUninitializedPause 在暂停期间用 /bootstrap 复核服务端状态：仍为 uninitialized 时
// 删除按 invalid_password 登记的暂停（服务端没有 owner，密码错误无法成立）。
// 该请求不带凭据、不计入登录失败次数；服务端已初始化或读取失败时保持暂停不变。
func (e *Engine) dropUninitializedPause(ctx context.Context, serverURL string) {
	pause := e.opts.Guard.Pause(serverURL)
	if pause == nil || pause.Code != connection.CodeInvalidPassword {
		return
	}
	state, err := e.opts.Client.BootstrapState(ctx, serverURL)
	if err != nil || state != "uninitialized" {
		return
	}
	e.opts.Guard.ClearUninitialized("server.uninitialized")
	e.logger.Info("服务端尚未初始化，解除按密码错误登记的暂停", "source", "sync.login")
}

func authPauseError(pause *authguard.Pause, now time.Time) error {
	return &connection.Error{
		Code:              pause.Code,
		Message:           pause.Message,
		RetryAfterSeconds: pause.RetryAfter(now),
	}
}

/* ---------- 推送 ---------- */

func (e *Engine) pushPending(ctx context.Context, serverURL, password string, token *string) error {
	for {
		ops, err := e.opts.DB.PendingOperations(ctx, fetchLimit)
		if err != nil {
			return err
		}
		if len(ops) == 0 {
			return nil
		}
		batch, err := buildBatch(ops)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}

		ids := make([]int64, 0, len(batch))
		for _, op := range batch {
			ids = append(ids, op.ID)
		}
		if err := e.opts.DB.MarkSubmitting(ctx, ids); err != nil {
			return err
		}

		response, err := e.pushBatch(ctx, serverURL, password, token, batch)
		if err != nil {
			// 网络或服务端失败：本批放回待提交，下轮重试。
			if _, resetErr := e.opts.DB.ResetSubmitting(ctx); resetErr != nil {
				e.logger.Warn("reset submitting after push failure failed", "err", resetErr)
			}
			return err
		}

		meta, err := e.opts.DB.Meta(ctx)
		if err != nil {
			return err
		}
		if response.SyncEpoch != meta.Epoch {
			// 纪元不符：丢弃整个队列、清游标，随后全量重拉。
			e.logger.Warn("sync epoch changed during push", "local", meta.Epoch, "server", response.SyncEpoch)
			return e.opts.DB.ResetForEpoch(ctx, response.SyncEpoch)
		}

		stop, err := e.applyPushResults(ctx, batch, response)
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
}

// buildBatch 按依赖边界拆批：create 与其后引用同一临时 id 的操作必须同批，单批不超过 100。
func buildBatch(ops []localdb.Operation) ([]localdb.Operation, error) {
	batch := make([]localdb.Operation, 0, batchLimit)
	for i := 0; i < len(ops); {
		group := []localdb.Operation{ops[i]}
		next := i + 1
		if ops[i].Action == "create" && ops[i].TempID != "" {
			for next < len(ops) && ops[next].EntityID == ops[i].TempID {
				group = append(group, ops[next])
				next++
			}
		}
		if len(group) > batchLimit {
			return nil, fmt.Errorf("依赖组超过单批上限 %d，无法在不拆散依赖的前提下推送", batchLimit)
		}
		if len(batch)+len(group) > batchLimit {
			break
		}
		batch = append(batch, group...)
		i = next
	}
	return batch, nil
}

func (e *Engine) pushBatch(ctx context.Context, serverURL, password string, token *string, batch []localdb.Operation) (connection.SyncPushResponse, error) {
	request := connection.SyncPushRequest{
		ClientBatchID: newBatchID(),
		Operations:    make([]connection.SyncOperation, 0, len(batch)),
	}
	for _, op := range batch {
		item := connection.SyncOperation{
			ClientOperationID: op.ClientOperationID,
			EntityType:        op.EntityType,
			Action:            op.Action,
			EntityID:          op.EntityID,
			TempID:            op.TempID,
			BaseVersion:       op.BaseVersion,
		}
		if op.Origin != "" {
			item.Origin = op.Origin
		}
		if op.Action != "delete" && len(op.Payload) > 0 {
			item.Payload = op.Payload
		}
		request.Operations = append(request.Operations, item)
	}

	for attempt := 0; ; attempt++ {
		response, err := e.opts.Client.PushOperations(ctx, serverURL, *token, request)
		if err == nil {
			return response, nil
		}
		if attempt == 0 && connection.AsError(err).Code == connection.CodeUnauthorized {
			newToken, refreshErr := e.refreshSession(ctx, serverURL, password)
			if refreshErr != nil {
				return response, refreshErr
			}
			*token = newToken
			continue
		}
		return response, err
	}
}

// applyPushResults 逐条落地推送结果；返回 stop 表示本周期不再推送后续批次。
func (e *Engine) applyPushResults(ctx context.Context, batch []localdb.Operation, response connection.SyncPushResponse) (bool, error) {
	results := make(map[string]connection.SyncResult, len(response.Results))
	for _, result := range response.Results {
		results[result.ClientOperationID] = result
	}
	mappings := make(map[string]connection.IDMapping, len(response.IDMappings))
	for _, mapping := range response.IDMappings {
		mappings[mapping.TempID] = mapping
	}

	stop := false
	for _, op := range batch {
		result, ok := results[op.ClientOperationID]
		if !ok {
			// 服务端漏回结果：保守地放回待提交并停止本周期。
			if err := e.opts.DB.SetOperationState(ctx, op.ID, localdb.StatePending, "", "", nil); err != nil {
				return true, err
			}
			stop = true
			continue
		}

		switch result.Status {
		case "applied", "duplicate":
			if op.Action == "create" {
				tempID := op.TempID
				if tempID == "" {
					tempID = op.EntityID
				}
				entityID := strings.TrimSpace(result.EntityID)
				if entityID == "" {
					if mapping, found := mappings[tempID]; found {
						entityID = mapping.EntityID
					}
				}
				if tempID != "" && entityID != "" {
					if err := e.opts.DB.ApplyIDMapping(ctx, op.EntityType, tempID, entityID, result.Version); err != nil {
						return true, err
					}
				}
			} else if op.EntityType == "task" && result.Version != nil {
				if err := e.opts.DB.SetLocalTaskVersion(ctx, op.EntityID, *result.Version); err != nil {
					return true, err
				}
			}
			if err := e.opts.DB.DeleteOperation(ctx, op.ID); err != nil {
				return true, err
			}

		case "conflict":
			fields := []byte("[]")
			message := "记录已被其他端修改"
			if result.Conflict != nil {
				if data, err := json.Marshal(result.Conflict.ConflictFields); err == nil {
					fields = data
				}
				if strings.TrimSpace(result.Conflict.Message) != "" {
					message = result.Conflict.Message
				}
			}
			if err := e.opts.DB.SetOperationState(ctx, op.ID, localdb.StateConflict, "VERSION_CONFLICT", message, fields); err != nil {
				return true, err
			}
			stop = true

		case "rejected":
			code := "REJECTED"
			message := "服务端拒绝该操作"
			if result.Error != nil {
				if strings.TrimSpace(result.Error.Code) != "" {
					code = result.Error.Code
				}
				if strings.TrimSpace(result.Error.Message) != "" {
					message = result.Error.Message
				}
			}
			if code == "GONE" {
				if err := e.opts.DB.ApplyPullChange(ctx, localdb.PullChange{
					EntityType: op.EntityType, EntityID: op.EntityID, Op: "delete",
				}, e.location()); err != nil {
					return true, err
				}
				if err := e.opts.DB.DeleteOperation(ctx, op.ID); err != nil {
					return true, err
				}
				continue
			}
			if code == "MODULE_DISABLED" {
				message = "模块已停用"
			}
			if err := e.opts.DB.SetOperationState(ctx, op.ID, localdb.StateFailed, code, message, nil); err != nil {
				return true, err
			}
			stop = true

		case "skipped":
			if err := e.opts.DB.SetOperationState(ctx, op.ID, localdb.StatePending, "", "", nil); err != nil {
				return true, err
			}
			stop = true

		default:
			if err := e.opts.DB.SetOperationState(ctx, op.ID, localdb.StatePending, "", "", nil); err != nil {
				return true, err
			}
			stop = true
		}
	}
	return stop, nil
}

/* ---------- 拉取 ---------- */

func (e *Engine) pullChanges(ctx context.Context, serverURL, password string, token *string) error {
	for page := 0; page < 10000; page++ {
		meta, err := e.opts.DB.Meta(ctx)
		if err != nil {
			return err
		}
		response, err := e.pullPage(ctx, serverURL, password, token, meta.PullSeq)
		if err != nil {
			return err
		}
		if response.SyncEpoch != meta.Epoch {
			e.logger.Warn("sync epoch changed during pull", "local", meta.Epoch, "server", response.SyncEpoch)
			if err := e.opts.DB.ResetForEpoch(ctx, response.SyncEpoch); err != nil {
				return err
			}
			continue
		}

		seen := make(map[string]struct{}, len(response.Changes))
		for _, change := range response.Changes {
			key := change.EntityType + "|" + change.EntityID + "|" + strconv.FormatInt(change.ChangeSeq, 10)
			if _, duplicate := seen[key]; duplicate {
				continue
			}
			seen[key] = struct{}{}
			if err := e.opts.DB.ApplyPullChange(ctx, localdb.PullChange{
				EntityType: change.EntityType,
				EntityID:   change.EntityID,
				Op:         change.Op,
				ChangeSeq:  change.ChangeSeq,
				Version:    change.Version,
				Entity:     change.Entity,
			}, e.location()); err != nil {
				return err
			}
		}

		if response.NextSeq < meta.PullSeq {
			return fmt.Errorf("拉取游标回退：nextSeq=%d, pullSeq=%d", response.NextSeq, meta.PullSeq)
		}
		now := e.now().UTC()
		if err := e.opts.DB.SetMeta(ctx, response.NextSeq, response.SyncEpoch, &now); err != nil {
			return err
		}
		if !response.HasMore {
			return nil
		}
		if response.NextSeq == meta.PullSeq {
			return nil
		}
	}
	return errors.New("拉取分页超过上限，已停止")
}

func (e *Engine) pullPage(ctx context.Context, serverURL, password string, token *string, sinceSeq int64) (connection.SyncPullResponse, error) {
	response, err := e.opts.Client.PullChanges(ctx, serverURL, *token, sinceSeq, pullLimit)
	if err == nil {
		return response, nil
	}
	if connection.AsError(err).Code == connection.CodeUnauthorized && strings.TrimSpace(*token) != "" {
		newToken, refreshErr := e.refreshSession(ctx, serverURL, password)
		if refreshErr != nil {
			return response, refreshErr
		}
		*token = newToken
		return e.opts.Client.PullChanges(ctx, serverURL, *token, sinceSeq, pullLimit)
	}
	return response, err
}

func newBatchID() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "batch_" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	return "batch_" + hex.EncodeToString(buffer)
}
