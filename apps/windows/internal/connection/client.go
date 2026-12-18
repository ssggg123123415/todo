// Package connection 实现 Windows 连接设置页的“连接测试”。
// 只使用系统端点 /healthz、/bootstrap 与 /auth/login，不调用任何业务接口。
package connection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"todo/windows/internal/version"
)

const (
	maxResponseBytes = 1 << 20
	requestTimeout   = 8 * time.Second
)

// 错误码与 Web 端展示一一对应。
const (
	CodeInvalidURL       = "invalid_url"
	CodeInsecureURL      = "insecure_url"
	CodeUnreachable      = "unreachable"
	CodeVersionUnsupport = "version_unsupported"
	CodeUninitialized    = "server_uninitialized"
	CodeInvalidPassword  = "invalid_password"
	CodeAccountLocked    = "account_locked"
	CodeRateLimited      = "rate_limited"
	CodeUnexpected       = "unexpected"

	// 模块开关专用错误码。
	CodeModuleConflict    = "module_conflict"
	CodeRestoreInProgress = "restore_in_progress"
	CodeModuleValidation  = "validation_error"
)

// Error 是连接测试的可展示错误。
type Error struct {
	Code              string
	Message           string
	RetryAfterSeconds int
	Err               error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + "：" + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// AsError 将任意错误归一为 *Error。
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var target *Error
	if errors.As(err, &target) {
		return target
	}
	return &Error{Code: CodeUnexpected, Message: "连接失败", Err: err}
}

// Result 是连接测试结果；失败时也可能返回已获取的部分信息。
type Result struct {
	Ok            bool   `json:"ok"`
	ServerURL     string `json:"serverUrl"`
	LatencyMS     int64  `json:"latencyMs"`
	APICompatible bool   `json:"apiCompatible"`
	State         string `json:"state"`
	Timezone      string `json:"timezone"`
	ServerTime    string `json:"serverTime"`
	Authenticated bool   `json:"authenticated"`
}

// CaptureOption 对应 /api/capture/parse 的 ambiguous[].options[]。
type CaptureOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// CaptureAmbiguity 对应 /api/capture/parse 的 ambiguous[]。
type CaptureAmbiguity struct {
	Field   string          `json:"field"`
	Options []CaptureOption `json:"options"`
}

// CaptureParseResult 是服务端在线解析结果，fields 保留原始 JSON 由调用方按模块解码。
type CaptureParseResult struct {
	Raw           string             `json:"raw"`
	Module        string             `json:"module"`
	Fields        json.RawMessage    `json:"fields"`
	Missing       []string           `json:"missing"`
	Ambiguous     []CaptureAmbiguity `json:"ambiguous"`
	ModuleEnabled bool               `json:"moduleEnabled"`
}

// ModuleSetting 对应 /api/modules 的模块开关。
type ModuleSetting struct {
	Module    string `json:"module"`
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updatedAt"`
}

// Client 是连接测试客户端。
type Client struct {
	http       *http.Client
	apiVersion string
}

// New 创建带超时的连接测试客户端。
func New() *Client {
	return &Client{
		http: &http.Client{
			Timeout: requestTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("redirect limit exceeded")
				}
				return nil
			},
		},
		apiVersion: version.APIMajorVersion,
	}
}

// NormalizeServerURL 校验服务地址：仅 http/https，无账号片段；非回环地址必须 HTTPS。
func NormalizeServerURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", &Error{Code: CodeInvalidURL, Message: "请输入服务地址"}
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return "", &Error{Code: CodeInvalidURL, Message: "服务地址格式不正确", Err: err}
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", &Error{Code: CodeInvalidURL, Message: "服务地址只支持 http 或 https"}
	}
	if parsed.Host == "" {
		return "", &Error{Code: CodeInvalidURL, Message: "服务地址缺少主机名"}
	}
	if parsed.User != nil {
		return "", &Error{Code: CodeInvalidURL, Message: "服务地址不能包含账号信息"}
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", &Error{Code: CodeInvalidURL, Message: "服务地址不能包含查询参数或片段"}
	}

	host := parsed.Hostname()
	if parsed.Scheme == "http" && !isLoopbackHost(host) {
		return "", &Error{Code: CodeInsecureURL, Message: "非本机服务地址必须使用 HTTPS"}
	}

	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func isLoopbackHost(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// ValidatePassword 按 PRD FR-06 / CR-008 校验密码长度 7–128 位。
func ValidatePassword(password string) error {
	length := utf8.RuneCountInString(password)
	if length < 7 || length > 128 {
		return &Error{Code: CodeInvalidPassword, Message: "密码需为 7–128 位"}
	}
	return nil
}

// Test 依次校验可达性、API 版本与访问密码。
// password 为空时只做可达性与版本检查；已初始化服务返回未初始化错误。
func (c *Client) Test(ctx context.Context, rawURL, password string) (Result, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return Result{ServerURL: strings.TrimSpace(rawURL)}, err
	}
	if password != "" {
		if err := ValidatePassword(password); err != nil {
			return Result{ServerURL: serverURL}, err
		}
	}

	result := Result{ServerURL: serverURL}
	started := time.Now()

	var health struct {
		Status string `json:"status"`
	}
	if status, _, err := c.getJSON(ctx, endpoint(serverURL, "/healthz"), nil, &health); err != nil {
		return result, unreachable(err)
	} else if status != http.StatusOK || health.Status != "ok" {
		return result, &Error{Code: CodeUnreachable, Message: fmt.Sprintf("服务健康检查返回 %d", status)}
	}

	var bootstrap struct {
		State      string  `json:"state"`
		Timezone   *string `json:"timezone"`
		ServerTime string  `json:"serverTime"`
	}
	status, _, err := c.getJSON(ctx, endpoint(serverURL, "/bootstrap"), func(req *http.Request) {
		req.Header.Set("X-Api-Version", c.apiVersion)
	}, &bootstrap)
	if err != nil {
		return result, unreachable(err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusUpgradeRequired:
		return result, &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	default:
		return result, &Error{Code: CodeUnexpected, Message: fmt.Sprintf("读取服务状态失败（HTTP %d）", status)}
	}
	if bootstrap.State == "" {
		return result, &Error{Code: CodeUnexpected, Message: "服务端返回的状态为空"}
	}

	result.APICompatible = true
	result.State = bootstrap.State
	result.ServerTime = bootstrap.ServerTime
	if bootstrap.Timezone != nil {
		result.Timezone = *bootstrap.Timezone
	}

	if bootstrap.State == "uninitialized" {
		return result, &Error{Code: CodeUninitialized, Message: "服务尚未初始化，请先在 Web 端完成初始化"}
	}

	if password != "" {
		var login struct {
			Owner *struct {
				Timezone string `json:"timezone"`
			} `json:"owner"`
		}
		status, headers, err := c.postJSON(ctx, endpoint(serverURL, "/auth/login"), map[string]string{"password": password}, &login)
		if err != nil {
			return result, unreachable(err)
		}
		switch status {
		case http.StatusOK:
			result.Authenticated = true
			if result.Timezone == "" && login.Owner != nil {
				result.Timezone = login.Owner.Timezone
			}
			if result.State == "unverified" {
				result.State = "verified"
			}
		case http.StatusUnauthorized:
			return result, c.loginRejected(ctx, serverURL)
		case http.StatusLocked:
			return result, &Error{Code: CodeAccountLocked, Message: "连续登录失败次数过多，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
		case http.StatusUpgradeRequired:
			return result, &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
		case http.StatusTooManyRequests:
			return result, &Error{Code: CodeRateLimited, Message: "请求过于频繁，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
		default:
			return result, &Error{Code: CodeUnexpected, Message: fmt.Sprintf("登录校验失败（HTTP %d）", status)}
		}
	}

	result.Ok = true
	result.LatencyMS = time.Since(started).Milliseconds()
	return result, nil
}

// ParseCapture 登录后调用服务端在线解析；不写入任何设置。
// 登录失败按连接测试的错误码返回，网络不可达归一为 CodeUnreachable。
func (c *Client) ParseCapture(ctx context.Context, rawURL, password, text string) (CaptureParseResult, error) {
	var result CaptureParseResult

	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return result, err
	}
	if err := ValidatePassword(password); err != nil {
		return result, err
	}

	token, err := c.authenticate(ctx, serverURL, password)
	if err != nil {
		return result, err
	}

	// 服务地址按部署约定已包含 API 基址（例如 http://127.0.0.1:8080/api）。
	status, headers, err := c.postJSONWithToken(ctx, endpoint(serverURL, "/capture/parse"), token, map[string]string{"text": text}, &result)
	if err != nil {
		return result, unreachable(err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return result, &Error{Code: CodeInvalidPassword, Message: "会话已失效，请重新连接"}
	case http.StatusUpgradeRequired:
		return result, &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	case http.StatusTooManyRequests:
		return result, &Error{Code: CodeRateLimited, Message: "请求过于频繁，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
	default:
		return result, &Error{Code: CodeUnexpected, Message: fmt.Sprintf("服务端解析失败（HTTP %d）", status)}
	}
	if strings.TrimSpace(result.Module) == "" {
		return result, &Error{Code: CodeUnexpected, Message: "服务端解析结果缺少模块"}
	}
	return result, nil
}

// authenticate 调用 /auth/login 换取会话令牌；错误码与连接测试保持一致。
func (c *Client) authenticate(ctx context.Context, serverURL, password string) (string, error) {
	var login struct {
		Token string `json:"token"`
	}
	status, headers, err := c.postJSON(ctx, endpoint(serverURL, "/auth/login"), map[string]string{"password": password}, &login)
	if err != nil {
		return "", unreachable(err)
	}
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return "", c.loginRejected(ctx, serverURL)
	case http.StatusLocked:
		return "", &Error{Code: CodeAccountLocked, Message: "连续登录失败次数过多，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
	case http.StatusUpgradeRequired:
		return "", &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	case http.StatusTooManyRequests:
		return "", &Error{Code: CodeRateLimited, Message: "请求过于频繁，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
	default:
		return "", &Error{Code: CodeUnexpected, Message: fmt.Sprintf("登录校验失败（HTTP %d）", status)}
	}
	token := strings.TrimSpace(login.Token)
	if token == "" {
		return "", &Error{Code: CodeUnexpected, Message: "服务端未返回会话令牌"}
	}
	return token, nil
}

// ListModules 登录后读取三个模块的开关状态。
func (c *Client) ListModules(ctx context.Context, rawURL, password string) ([]ModuleSetting, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return nil, err
	}
	if err := ValidatePassword(password); err != nil {
		return nil, err
	}
	token, err := c.authenticate(ctx, serverURL, password)
	if err != nil {
		return nil, err
	}

	status, headers, body, err := c.doAPI(ctx, http.MethodGet, endpoint(serverURL, "/modules"), token, nil)
	if err != nil {
		return nil, unreachable(err)
	}
	if status != http.StatusOK {
		return nil, moduleRequestError(status, headers, body, "读取模块状态")
	}
	var result struct {
		Items []ModuleSetting `json:"items"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, &Error{Code: CodeUnexpected, Message: "服务端模块状态格式不正确", Err: err}
	}
	return result.Items, nil
}

// UpdateModule 登录后提交模块开关；200 响应体即服务端当前状态。
func (c *Client) UpdateModule(ctx context.Context, rawURL, password, module string, enabled bool) (ModuleSetting, error) {
	var result ModuleSetting

	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return result, err
	}
	if err := ValidatePassword(password); err != nil {
		return result, err
	}
	token, err := c.authenticate(ctx, serverURL, password)
	if err != nil {
		return result, err
	}

	status, headers, body, err := c.doAPI(ctx, http.MethodPatch,
		endpoint(serverURL, "/modules/"+url.PathEscape(module)), token, map[string]bool{"enabled": enabled})
	if err != nil {
		return result, unreachable(err)
	}
	if status != http.StatusOK {
		return result, moduleRequestError(status, headers, body, "更新模块开关")
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return result, &Error{Code: CodeUnexpected, Message: "服务端模块状态格式不正确", Err: err}
	}
	if strings.TrimSpace(result.Module) == "" {
		result.Module = module
	}
	return result, nil
}

type apiErrorBody struct {
	Code    string  `json:"code"`
	Message string  `json:"message"`
	Field   *string `json:"field"`
}

// moduleRequestError 按错误体与状态码归一模块接口失败。
func moduleRequestError(status int, headers http.Header, body []byte, action string) error {
	var parsed apiErrorBody
	_ = json.Unmarshal(body, &parsed)
	message := strings.TrimSpace(parsed.Message)

	switch status {
	case http.StatusUnauthorized:
		return &Error{Code: CodeInvalidPassword, Message: "会话已失效，请重新连接"}
	case http.StatusUpgradeRequired:
		return &Error{Code: CodeVersionUnsupport, Message: "服务端 API 版本与客户端不兼容，请升级客户端"}
	case http.StatusTooManyRequests:
		return &Error{Code: CodeRateLimited, Message: "请求过于频繁，请稍后再试", RetryAfterSeconds: retryAfterSeconds(headers)}
	case http.StatusConflict:
		code := CodeModuleConflict
		if parsed.Code == "RESTORE_IN_PROGRESS" {
			code = CodeRestoreInProgress
		}
		if message == "" {
			message = "模块正在恢复数据，暂不能修改"
		}
		return &Error{Code: code, Message: message}
	case http.StatusUnprocessableEntity:
		if message == "" {
			message = "模块开关参数不正确"
		}
		return &Error{Code: CodeModuleValidation, Message: message}
	default:
		if message == "" {
			message = fmt.Sprintf("%s失败（HTTP %d）", action, status)
		}
		return &Error{Code: CodeUnexpected, Message: message}
	}
}

// loginRejected 把 /auth/login 的 401 细分为两种情形：
// 服务端尚未初始化时没有 owner，密码无法判定为错误，按 server_uninitialized 返回；
// 只有能确认服务端已初始化（或无法读取状态）时才按 invalid_password 处理。
func (c *Client) loginRejected(ctx context.Context, serverURL string) *Error {
	if state, err := c.bootstrapState(ctx, serverURL); err == nil && state == "uninitialized" {
		return &Error{Code: CodeUninitialized, Message: "服务尚未初始化，请先在 Web 端完成初始化"}
	}
	return &Error{Code: CodeInvalidPassword, Message: "访问密码错误"}
}

// BootstrapState 读取 /bootstrap 的访问三态（uninitialized / unverified / verified），
// 供后台同步在暂停期间判断服务端是否仍未初始化。
func (c *Client) BootstrapState(ctx context.Context, rawURL string) (string, error) {
	serverURL, err := NormalizeServerURL(rawURL)
	if err != nil {
		return "", err
	}
	return c.bootstrapState(ctx, serverURL)
}

// bootstrapState 请求 /bootstrap 并返回 state；非 200 或空状态视为读取失败。
func (c *Client) bootstrapState(ctx context.Context, serverURL string) (string, error) {
	var payload struct {
		State string `json:"state"`
	}
	status, _, err := c.getJSON(ctx, endpoint(serverURL, "/bootstrap"), func(req *http.Request) {
		req.Header.Set("X-Api-Version", c.apiVersion)
	}, &payload)
	if err != nil {
		return "", unreachable(err)
	}
	if status != http.StatusOK {
		return "", &Error{Code: CodeUnexpected, Message: fmt.Sprintf("读取服务状态失败（HTTP %d）", status)}
	}
	if strings.TrimSpace(payload.State) == "" {
		return "", &Error{Code: CodeUnexpected, Message: "服务端返回的状态为空"}
	}
	return payload.State, nil
}

func endpoint(base, suffix string) string {
	return strings.TrimRight(base, "/") + suffix
}

func (c *Client) getJSON(ctx context.Context, target string, decorate func(*http.Request), out any) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "TodoWindowsClient/"+version.Version)
	if decorate != nil {
		decorate(req)
	}
	return c.doJSON(req, out)
}

func (c *Client) postJSON(ctx context.Context, target string, payload any, out any) (int, http.Header, error) {
	return c.postJSONWithToken(ctx, target, "", payload, out)
}

func (c *Client) postJSONWithToken(ctx context.Context, target, token string, payload any, out any) (int, http.Header, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "TodoWindowsClient/"+version.Version)
	req.Header.Set("X-Api-Version", c.apiVersion)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.doJSON(req, out)
}

func (c *Client) doJSON(req *http.Request, out any) (int, http.Header, error) {
	status, headers, body, err := c.doRequest(req)
	if err != nil {
		return status, headers, err
	}
	if out != nil && len(body) > 0 {
		_ = json.Unmarshal(body, out)
	}
	return status, headers, nil
}

// doAPI 发送带会话令牌的 JSON 请求并返回原始响应体，便于按状态码解码错误体。
func (c *Client) doAPI(ctx context.Context, method, target, token string, payload any) (int, http.Header, []byte, error) {
	var reader io.Reader
	if payload != nil {
		body, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, nil, err
		}
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "TodoWindowsClient/"+version.Version)
	req.Header.Set("X-Api-Version", c.apiVersion)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return c.doRequest(req)
}

func (c *Client) doRequest(req *http.Request) (int, http.Header, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, body, nil
}

func retryAfterSeconds(header http.Header) int {
	if header == nil {
		return 0
	}
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return 0
	}
	seconds := 0
	if _, err := fmt.Sscanf(value, "%d", &seconds); err != nil || seconds < 0 {
		return 0
	}
	return seconds
}

func unreachable(err error) error {
	return &Error{Code: CodeUnreachable, Message: "无法连接，请检查服务地址或服务状态", Err: err}
}
