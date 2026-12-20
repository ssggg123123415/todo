// Package bridge 实现 D-7 第二节的 WebView2 消息桥。
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"todo/windows/internal/capture"
	"todo/windows/internal/connection"
)

const (
	maxURLLength      = 2048
	maxNoticeIDLength = 200
	maxHotkeyLength   = 100
	// maxOperationIDLength 限制 capture.commit 可选 clientOperationId 的长度。
	maxOperationIDLength = 128
)

// Backend 由应用层实现。
type Backend interface {
	HostInfo() map[string]any
	SyncState(ctx context.Context) (map[string]any, error)
	Queue(ctx context.Context, limit, offset int) (map[string]any, error)
	RetryFailed(ctx context.Context) (int, bool, error)
	ResolveConflict(ctx context.Context, entityType, entityID, keep string) (any, error)
	ConsumeNotice(noticeID string) (bool, error)
	OpenDeepLink(raw string) map[string]any
	AppReady()
	Settings() map[string]any
	SaveConnection(serverURL, password string) error
	TestConnection(ctx context.Context, serverURL, password string) (any, error)
	SetAutostart(enabled bool) (bool, error)
	SetHotkey(text string) (string, bool, error)

	Modules(ctx context.Context) (any, error)
	SetModuleEnabled(ctx context.Context, module string, enabled bool, force ...bool) (any, error)

	// ConfirmUnbind 由壳层给出本地断言后确认解绑（CAP-GAP-14 客户端扩展）。
	ConfirmUnbind(ctx context.Context) (any, error)

	CaptureParse(ctx context.Context, text string, selection ...capture.Selection) (any, error)
	CaptureCommit(ctx context.Context, text string, selection ...capture.Selection) (any, error)
	CaptureCommitWithOptions(ctx context.Context, text string, options capture.CommitOptions) (any, error)
	CaptureDraft() string
	SaveCaptureDraft(text string) error
	ClearCaptureDraft() error
	CloseCapture()
	OpenMain(route string)
	ListLocalTasks(ctx context.Context) (any, error)
	SetLocalTaskStatus(ctx context.Context, taskID, status string) (any, error)
	RemindersState(ctx context.Context) (map[string]any, error)
}

// Responder 由 WebHost 实现。
type Responder interface {
	SendResponse(id int64, ok bool, result any, code, message string)
	Emit(event string, payload any)
}

// Error 是可携带错误码的桥业务错误。
type Error struct {
	Code    string
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + "：" + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// Bridge 处理 Web → 壳层请求。
type Bridge struct {
	backend   Backend
	responder Responder
}

// New 创建桥。
func New(backend Backend) *Bridge {
	return &Bridge{backend: backend}
}

// SetResponder 在页面加载前注入 WebHost。
func (b *Bridge) SetResponder(responder Responder) {
	b.responder = responder
}

type request struct {
	ID     int64           `json:"id"`
	Type   string          `json:"type"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    string
	Message string
}

func (e *rpcError) Error() string { return e.Message }

// Handle 接收 WebView2 消息。只有 type=request 才处理；回显的请求会被忽略。
func (b *Bridge) Handle(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	var req request
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		return
	}
	if req.Type != "request" || req.Method == "" {
		return
	}
	if b.responder == nil {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		result, rpcErr := b.dispatch(ctx, req)
		if rpcErr != nil {
			b.responder.SendResponse(req.ID, false, nil, rpcErr.Code, rpcErr.Message)
			return
		}
		b.responder.SendResponse(req.ID, true, result, "", "")
	}()
}

func (b *Bridge) dispatch(ctx context.Context, req request) (any, *rpcError) {
	switch req.Method {
	case "host.getInfo":
		return b.backend.HostInfo(), nil

	case "sync.getState":
		state, err := b.backend.SyncState(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		return state, nil

	case "sync.getQueue":
		var params struct {
			Limit  int `json:"limit"`
			Offset int `json:"offset"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		if params.Limit <= 0 {
			params.Limit = 50
		}
		if params.Limit > 200 {
			return nil, &rpcError{Code: "invalid_params", Message: "limit 不能超过 200"}
		}
		if params.Offset < 0 {
			return nil, &rpcError{Code: "invalid_params", Message: "offset 不能为负数"}
		}
		queue, err := b.backend.Queue(ctx, params.Limit, params.Offset)
		if err != nil {
			return nil, mapError(err)
		}
		return queue, nil

	case "sync.retry":
		retried, running, err := b.backend.RetryFailed(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		if running {
			return map[string]any{"accepted": false, "reason": "running"}, nil
		}
		return map[string]any{"accepted": true, "retried": retried}, nil

	case "sync.resolveConflict":
		var params struct {
			EntityType string `json:"entityType"`
			EntityID   string `json:"entityId"`
			Keep       string `json:"keep"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		if strings.TrimSpace(params.EntityType) == "" || strings.TrimSpace(params.EntityID) == "" {
			return nil, &rpcError{Code: "invalid_params", Message: "entityType 与 entityId 不能为空"}
		}
		keep := strings.ToLower(strings.TrimSpace(params.Keep))
		if keep != "local" && keep != "server" {
			return nil, &rpcError{Code: "invalid_params", Message: "keep 只能是 local 或 server"}
		}
		result, err := b.backend.ResolveConflict(ctx, params.EntityType, params.EntityID, keep)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "notice.consume":
		var params struct {
			NoticeID string `json:"noticeId"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		params.NoticeID = strings.TrimSpace(params.NoticeID)
		if params.NoticeID == "" || len(params.NoticeID) > maxNoticeIDLength {
			return nil, &rpcError{Code: "invalid_params", Message: "noticeId 非法"}
		}
		consumed, err := b.backend.ConsumeNotice(params.NoticeID)
		if err != nil {
			return nil, mapError(err)
		}
		return map[string]any{"consumed": consumed}, nil

	case "deeplink.open":
		var params struct {
			URL string `json:"url"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		params.URL = strings.TrimSpace(params.URL)
		if params.URL == "" || len(params.URL) > maxURLLength {
			return nil, &rpcError{Code: "invalid_params", Message: "深链地址非法"}
		}
		return b.backend.OpenDeepLink(params.URL), nil

	case "app.ready":
		b.backend.AppReady()
		return map[string]any{"ready": true}, nil

	case "settings.get":
		return b.backend.Settings(), nil

	case "settings.saveConnection":
		var params struct {
			ServerURL string `json:"serverUrl"`
			Password  string `json:"password"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		params.ServerURL = strings.TrimSpace(params.ServerURL)
		if params.ServerURL == "" || len(params.ServerURL) > maxURLLength {
			return nil, &rpcError{Code: "invalid_params", Message: "服务地址非法"}
		}
		if len(params.Password) > 128 {
			return nil, &rpcError{Code: "invalid_params", Message: "密码长度非法"}
		}
		if err := b.backend.SaveConnection(params.ServerURL, params.Password); err != nil {
			return nil, mapError(err)
		}
		return map[string]any{"saved": true}, nil

	case "settings.testConnection":
		var params struct {
			ServerURL string `json:"serverUrl"`
			Password  string `json:"password"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		params.ServerURL = strings.TrimSpace(params.ServerURL)
		if len(params.ServerURL) > maxURLLength {
			return nil, &rpcError{Code: "invalid_params", Message: "服务地址非法"}
		}
		result, err := b.backend.TestConnection(ctx, params.ServerURL, params.Password)
		if err != nil {
			// D-7 §2.7：连接测试失败也以 ConnectionTestResult 返回，不抛 RPC 异常。
			connectionErr := connection.AsError(err)
			failure := map[string]any{
				"ok":      false,
				"code":    connectionErr.Code,
				"message": connectionErr.Message,
			}
			if connectionErr.RetryAfterSeconds > 0 {
				failure["retryAfterSeconds"] = connectionErr.RetryAfterSeconds
			}
			return failure, nil
		}
		return result, nil

	case "settings.setAutostart":
		var params struct {
			Enabled bool `json:"enabled"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		effective, err := b.backend.SetAutostart(params.Enabled)
		result := map[string]any{"enabled": effective}
		if err != nil {
			result["error"] = err.Error()
		}
		return result, nil

	case "settings.setHotkey":
		var params struct {
			Hotkey string `json:"hotkey"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		params.Hotkey = strings.TrimSpace(params.Hotkey)
		if params.Hotkey == "" || len(params.Hotkey) > maxHotkeyLength {
			return nil, &rpcError{Code: "invalid_params", Message: "快捷键非法"}
		}
		canonical, active, err := b.backend.SetHotkey(params.Hotkey)
		if err != nil {
			var bridgeErr *Error
			if errors.As(err, &bridgeErr) && bridgeErr.Code == "hotkey_conflict" {
				return map[string]any{"hotkey": canonical, "active": false, "error": "hotkey_conflict"}, nil
			}
			return nil, mapError(err)
		}
		return map[string]any{"hotkey": canonical, "active": active}, nil

	case "modules.list":
		result, err := b.backend.Modules(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "modules.setEnabled":
		var params struct {
			Module  string `json:"module"`
			Enabled bool   `json:"enabled"`
			Force   bool   `json:"force"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		switch params.Module {
		case "tasks", "finance", "health":
		default:
			return nil, &rpcError{Code: "invalid_params", Message: "module 必须是 tasks、finance 或 health"}
		}
		result, err := b.backend.SetModuleEnabled(ctx, params.Module, params.Enabled, params.Force)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "device.confirmUnbind":
		// 无参数：本地队列/草稿断言只由壳层给出，页面不得硬传 true（CAP-GAP-14）。
		result, err := b.backend.ConfirmUnbind(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "capture.parse":
		var params struct {
			Text        string `json:"text"`
			ProjectID   string `json:"projectId"`
			WorkspaceID string `json:"workspaceId"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		if len([]rune(params.Text)) > capture.MaxTextRunes {
			return nil, &rpcError{Code: "invalid_params", Message: "捕获文本不能超过 2000 字"}
		}
		result, err := b.backend.CaptureParse(ctx, params.Text, capture.Selection{
			ProjectID:   params.ProjectID,
			WorkspaceID: params.WorkspaceID,
		})
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "capture.commit":
		var params struct {
			Text              string `json:"text"`
			ProjectID         string `json:"projectId"`
			WorkspaceID       string `json:"workspaceId"`
			ClientOperationID string `json:"clientOperationId"`
			Fields            *struct {
				Title       string  `json:"title"`
				DueDate     *string `json:"dueDate"`
				DueTime     *string `json:"dueTime"`
				Priority    *string `json:"priority"`
				ProjectID   *string `json:"projectId"`
				WorkspaceID *string `json:"workspaceId"`
				ProjectName *string `json:"projectName"`
			} `json:"fields"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		if len([]rune(params.Text)) > capture.MaxTextRunes {
			return nil, &rpcError{Code: "invalid_params", Message: "捕获文本不能超过 2000 字"}
		}
		clientOperationID := strings.TrimSpace(params.ClientOperationID)
		if len([]rune(clientOperationID)) > maxOperationIDLength {
			return nil, &rpcError{Code: "invalid_params", Message: "clientOperationId 过长"}
		}
		var fields *capture.TaskFields
		if params.Fields != nil {
			if len([]rune(strings.TrimSpace(params.Fields.Title))) > capture.MaxTitleRunes {
				return nil, &rpcError{Code: "invalid_params", Message: "任务标题不能超过 200 字"}
			}
			fields = &capture.TaskFields{
				Title:       params.Fields.Title,
				DueDate:     params.Fields.DueDate,
				DueTime:     params.Fields.DueTime,
				Priority:    params.Fields.Priority,
				ProjectName: params.Fields.ProjectName,
				ProjectID:   params.Fields.ProjectID,
				WorkspaceID: params.Fields.WorkspaceID,
			}
		}
		result, err := b.backend.CaptureCommitWithOptions(ctx, params.Text, capture.CommitOptions{
			Selection: capture.Selection{
				ProjectID:   params.ProjectID,
				WorkspaceID: params.WorkspaceID,
			},
			Fields:            fields,
			ClientOperationID: clientOperationID,
		})
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "capture.getDraft":
		return map[string]any{"text": b.backend.CaptureDraft()}, nil

	case "capture.saveDraft":
		var params struct {
			Text string `json:"text"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		if len([]rune(params.Text)) > capture.MaxTextRunes {
			return nil, &rpcError{Code: "invalid_params", Message: "捕获文本不能超过 2000 字"}
		}
		if err := b.backend.SaveCaptureDraft(params.Text); err != nil {
			return nil, mapError(err)
		}
		return map[string]any{"saved": true}, nil

	case "capture.clearDraft":
		if err := b.backend.ClearCaptureDraft(); err != nil {
			return nil, mapError(err)
		}
		return map[string]any{"cleared": true}, nil

	case "capture.close":
		b.backend.CloseCapture()
		return map[string]any{"closed": true}, nil

	case "capture.openMain":
		var params struct {
			Route string `json:"route"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		b.backend.OpenMain(strings.TrimSpace(params.Route))
		return map[string]any{"opened": true}, nil

	case "tasks.list":
		result, err := b.backend.ListLocalTasks(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "tasks.setStatus":
		var params struct {
			TaskID string `json:"taskId"`
			Status string `json:"status"`
		}
		if err := decodeParams(req.Params, &params); err != nil {
			return nil, err
		}
		result, err := b.backend.SetLocalTaskStatus(ctx, params.TaskID, params.Status)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	case "reminders.getState":
		result, err := b.backend.RemindersState(ctx)
		if err != nil {
			return nil, mapError(err)
		}
		return result, nil

	default:
		return nil, &rpcError{Code: "method_not_found", Message: "不支持的桥方法"}
	}
}

func decodeParams(raw json.RawMessage, out any) *rpcError {
	if len(raw) == 0 || string(raw) == "null" {
		raw = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return &rpcError{Code: "invalid_params", Message: "参数格式不正确"}
	}
	return nil
}

func mapError(err error) *rpcError {
	if err == nil {
		return nil
	}
	var connectionErr *connection.Error
	if errors.As(err, &connectionErr) {
		return &rpcError{Code: connectionErr.Code, Message: connectionErr.Message}
	}
	var bridgeErr *Error
	if errors.As(err, &bridgeErr) {
		return &rpcError{Code: bridgeErr.Code, Message: bridgeErr.Message}
	}
	return &rpcError{Code: "operation_failed", Message: fmt.Sprintf("操作失败：%v", err)}
}
