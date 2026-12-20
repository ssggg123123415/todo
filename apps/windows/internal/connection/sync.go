package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// 同步接口专用错误码；与连接测试错误码区分，便于同步引擎决定重试策略。
const (
	CodeUnauthorized       = "unauthorized"
	CodeForbidden          = "forbidden"
	CodeConflict           = "conflict"
	CodeBackupInProgress   = "backup_in_progress"
	CodeGone               = "gone"
	CodeServerError        = "server_error"
	CodeDeviceAlreadyBound = "device_already_bound"
	CodeDeviceNotBound     = "device_not_bound"
	// CodeLocalDataPending 对应设备确认解绑时服务端判定本地仍有未同步内容（409 LOCAL_DATA_PENDING）。
	CodeLocalDataPending = "local_data_pending"
	// CodeUnbindNotPending 对应设备确认解绑时不存在待确认的解绑请求（409 UNBIND_NOT_PENDING）。
	CodeUnbindNotPending = "unbind_not_pending"
)

// DeviceInfo 对应 GET /device 与 POST /device/bind 的响应体。
type DeviceInfo struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	Platform    string `json:"platform"`
	Status      string `json:"status"`
	BoundAt     string `json:"boundAt"`
}

// SyncOperation 对应 /sync/push 的 operations[]。
type SyncOperation struct {
	ClientOperationID string          `json:"clientOperationId"`
	EntityType        string          `json:"entityType"`
	Action            string          `json:"action"`
	Origin            string          `json:"origin,omitempty"`
	EntityID          string          `json:"entityId,omitempty"`
	TempID            string          `json:"tempId,omitempty"`
	BaseVersion       *int64          `json:"baseVersion,omitempty"`
	Payload           json.RawMessage `json:"payload,omitempty"`
}

// SyncPushRequest 是 /sync/push 请求体。
type SyncPushRequest struct {
	ClientBatchID string `json:"clientBatchId"`
	Operations    []SyncOperation
}

// MarshalJSON 保证 operations 始终序列化为数组。
func (r SyncPushRequest) MarshalJSON() ([]byte, error) {
	type alias SyncPushRequest
	value := alias(r)
	if value.Operations == nil {
		value.Operations = []SyncOperation{}
	}
	return json.Marshal(value)
}

// SyncError 对应推送结果里的 error。
type SyncError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field"`
	Details any    `json:"details"`
}

// SyncConflict 对应推送结果里的 conflict。
type SyncConflict struct {
	Code           string          `json:"code"`
	Message        string          `json:"message"`
	ServerRecord   json.RawMessage `json:"serverRecord"`
	ClientRecord   json.RawMessage `json:"clientRecord"`
	ConflictFields []string        `json:"conflictFields"`
}

// SyncResult 是单条操作的推送结果。
type SyncResult struct {
	ClientOperationID string          `json:"clientOperationId"`
	Status            string          `json:"status"`
	EntityType        string          `json:"entityType"`
	TempID            string          `json:"tempId"`
	EntityID          string          `json:"entityId"`
	Version           *int64          `json:"version"`
	Entity            json.RawMessage `json:"entity"`
	Conflict          *SyncConflict   `json:"conflict"`
	Error             *SyncError      `json:"error"`
}

// IDMapping 是服务端回填的临时 id 映射。
type IDMapping struct {
	TempID     string `json:"tempId"`
	EntityID   string `json:"entityId"`
	EntityType string `json:"entityType"`
}

// SyncPushResponse 是 /sync/push 响应体。
type SyncPushResponse struct {
	ClientBatchID string       `json:"clientBatchId"`
	Results       []SyncResult `json:"results"`
	IDMappings    []IDMapping  `json:"idMappings"`
	ServerSeq     int64        `json:"serverSeq"`
	ServerTime    string       `json:"serverTime"`
	SyncEpoch     int64        `json:"syncEpoch"`
}

// SyncChange 是 /sync/pull 的单条变更。
type SyncChange struct {
	EntityType string          `json:"entityType"`
	EntityID   string          `json:"entityId"`
	Op         string          `json:"op"`
	ChangeSeq  int64           `json:"changeSeq"`
	Version    *int64          `json:"version"`
	Entity     json.RawMessage `json:"entity"`
}

// SyncPullResponse 是 /sync/pull 响应体。
type SyncPullResponse struct {
	NextSeq    int64        `json:"nextSeq"`
	HasMore    bool         `json:"hasMore"`
	SyncEpoch  int64        `json:"syncEpoch"`
	ServerTime string       `json:"serverTime"`
	Changes    []SyncChange `json:"changes"`
}

// Project 对应 GET /projects 的条目。
type Project struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspaceId"`
	Name        string  `json:"name"`
	Version     int     `json:"version"`
	DeletedAt   *string `json:"deletedAt"`
}

// ListProjects 读取项目列表；workspaceID 非空时按工作区过滤（CR-007 消歧用）。
func (c *Client) ListProjects(ctx context.Context, rawURL, password, workspaceID string) ([]Project, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return nil, err
	}
	token, err := c.authenticate(ctx, serverURL, password)
	if err != nil {
		return nil, err
	}
	target := endpoint(serverURL, "/projects")
	if strings.TrimSpace(workspaceID) != "" {
		target += "?workspaceId=" + url.QueryEscape(workspaceID)
	}
	status, headers, body, err := c.doAPI(ctx, http.MethodGet, target, token, nil)
	if err != nil {
		return nil, unreachable(err)
	}
	if status != http.StatusOK {
		return nil, syncRequestError(status, headers, body, "读取项目")
	}
	var payload struct {
		Items []Project `json:"items"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &Error{Code: CodeUnexpected, Message: "服务端项目列表格式不正确", Err: err}
	}
	return payload.Items, nil
}

// Login 用访问密码换取会话令牌。
func (c *Client) Login(ctx context.Context, rawURL, password string) (string, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return "", err
	}
	return c.authenticate(ctx, serverURL, password)
}

// GetDevice 查询当前激活设备；无绑定返回 nil。
func (c *Client) GetDevice(ctx context.Context, rawURL, token string) (*DeviceInfo, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return nil, err
	}
	status, headers, body, err := c.doAPI(ctx, http.MethodGet, endpoint(serverURL, "/device"), token, nil)
	if err != nil {
		return nil, unreachable(err)
	}
	if status != http.StatusOK {
		return nil, syncRequestError(status, headers, body, "读取设备")
	}
	var device *DeviceInfo
	if len(body) == 0 || string(body) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(body, &device); err != nil {
		return nil, &Error{Code: CodeUnexpected, Message: "服务端设备信息格式不正确", Err: err}
	}
	return device, nil
}

// BindDevice 把当前会话绑定为激活设备。
func (c *Client) BindDevice(ctx context.Context, rawURL, token, deviceKey, displayName string) (DeviceInfo, error) {
	var device DeviceInfo

	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return device, err
	}
	status, headers, body, err := c.doAPI(ctx, http.MethodPost, endpoint(serverURL, "/device/bind"), token, map[string]string{
		"deviceKey":   deviceKey,
		"displayName": displayName,
	})
	if err != nil {
		return device, unreachable(err)
	}
	if status != http.StatusCreated {
		return device, syncRequestError(status, headers, body, "绑定设备")
	}
	if err := json.Unmarshal(body, &device); err != nil {
		return device, &Error{Code: CodeUnexpected, Message: "服务端设备信息格式不正确", Err: err}
	}
	return device, nil
}

// ConfirmUnbind 以当前会话确认解绑。断言为假或没有待确认请求时返回
// CodeLocalDataPending / CodeUnbindNotPending，由调用方决定恢复同步与提示。
func (c *Client) ConfirmUnbind(ctx context.Context, rawURL, token string, localQueueEmpty, draftEmpty bool) error {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return err
	}
	status, headers, body, err := c.doAPI(ctx, http.MethodPost, endpoint(serverURL, "/device/unbind-confirmations"), token, map[string]bool{
		"localQueueEmpty": localQueueEmpty,
		"draftEmpty":      draftEmpty,
	})
	if err != nil {
		return unreachable(err)
	}
	if status != http.StatusNoContent {
		return syncRequestError(status, headers, body, "确认解绑")
	}
	return nil
}

// PullChanges 拉取增量变更。
func (c *Client) PullChanges(ctx context.Context, rawURL, token string, sinceSeq int64, limit int) (SyncPullResponse, error) {
	var result SyncPullResponse

	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return result, err
	}
	target := endpoint(serverURL, "/sync/pull") +
		"?sinceSeq=" + url.QueryEscape(fmt.Sprintf("%d", sinceSeq)) +
		"&limit=" + url.QueryEscape(fmt.Sprintf("%d", limit))
	status, headers, body, err := c.doAPI(ctx, http.MethodGet, target, token, nil)
	if err != nil {
		return result, unreachable(err)
	}
	if status != http.StatusOK {
		return result, syncRequestError(status, headers, body, "拉取变更")
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return result, &Error{Code: CodeUnexpected, Message: "服务端拉取结果格式不正确", Err: err}
	}
	return result, nil
}

// PushOperations 提交一批离线操作。
func (c *Client) PushOperations(ctx context.Context, rawURL, token string, request SyncPushRequest) (SyncPushResponse, error) {
	var result SyncPushResponse

	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return result, err
	}
	status, headers, body, err := c.doAPI(ctx, http.MethodPost, endpoint(serverURL, "/sync/push"), token, request)
	if err != nil {
		return result, unreachable(err)
	}
	if status != http.StatusOK {
		return result, syncRequestError(status, headers, body, "推送同步")
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return result, &Error{Code: CodeUnexpected, Message: "服务端推送结果格式不正确", Err: err}
	}
	return result, nil
}

// syncRequestError 按状态码与错误体归一同步接口失败。
func syncRequestError(status int, headers http.Header, body []byte, action string) error {
	var parsed apiErrorBody
	_ = json.Unmarshal(body, &parsed)
	code := strings.TrimSpace(parsed.Code)
	message := strings.TrimSpace(parsed.Message)

	switch status {
	case http.StatusUnauthorized:
		return &Error{Code: CodeUnauthorized, Message: "会话已失效，请重新连接"}
	case http.StatusForbidden:
		if message == "" {
			message = "同步需要设备会话"
		}
		return &Error{Code: CodeForbidden, Message: message}
	case http.StatusConflict:
		switch code {
		case "RESTORE_IN_PROGRESS":
			return &Error{Code: CodeRestoreInProgress, Message: firstNonEmpty(message, "服务正在恢复数据，请稍后再试")}
		case "BACKUP_IN_PROGRESS":
			return &Error{Code: CodeBackupInProgress, Message: firstNonEmpty(message, "服务正在备份数据，请稍后再试")}
		case "DEVICE_ALREADY_BOUND":
			return &Error{Code: CodeDeviceAlreadyBound, Message: firstNonEmpty(message, "设备已被其他会话绑定")}
		case "DEVICE_NOT_BOUND":
			return &Error{Code: CodeDeviceNotBound, Message: firstNonEmpty(message, "当前没有已绑定的设备")}
		case "LOCAL_DATA_PENDING":
			return &Error{Code: CodeLocalDataPending, Message: firstNonEmpty(message, "本地仍有未同步的数据")}
		case "UNBIND_NOT_PENDING":
			return &Error{Code: CodeUnbindNotPending, Message: firstNonEmpty(message, "当前没有待确认的解绑请求")}
		case "VERSION_CONFLICT":
			return &Error{Code: CodeConflict, Message: firstNonEmpty(message, "记录已被其他端修改")}
		default:
			return &Error{Code: CodeConflict, Message: firstNonEmpty(message, "同步冲突")}
		}
	case http.StatusGone:
		return &Error{Code: CodeGone, Message: firstNonEmpty(message, "记录已删除")}
	case http.StatusUnprocessableEntity:
		return &Error{Code: CodeModuleValidation, Message: firstNonEmpty(message, "同步参数不正确")}
	case http.StatusPreconditionFailed:
		return &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	case http.StatusUpgradeRequired:
		return &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	case http.StatusTooManyRequests:
		return &Error{Code: CodeRateLimited, Message: firstNonEmpty(message, "请求过于频繁，请稍后再试"), RetryAfterSeconds: retryAfterSeconds(headers)}
	default:
		if status >= 500 {
			return &Error{Code: CodeServerError, Message: firstNonEmpty(message, fmt.Sprintf("%s失败（HTTP %d）", action, status))}
		}
		return &Error{Code: CodeUnexpected, Message: firstNonEmpty(message, fmt.Sprintf("%s失败（HTTP %d）", action, status))}
	}
}

func firstNonEmpty(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}
