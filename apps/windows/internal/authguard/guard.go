// Package authguard 记录后台自动认证的暂停状态。
//
// 服务端把登录失败计数与手动登录、连接测试、后台会话恢复共用；后台若是拿到
// invalid_password / account_locked 仍按固定退避反复 Login，会迅速触发 5 次/15 分钟锁定。
// 本包按“规范化服务地址 + 凭据版本”记录暂停：同一凭据版本收到上述错误后不再自动登录，
// 只有凭据更新或用户明确重试才恢复。凭据版本是保存凭据时生成的随机标识，暂停记录本身
// 不包含密码，也不包含可离线枚举的密码摘要。
package authguard

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"todo/windows/internal/connection"
)

// 与服务端 /auth/login 对应的错误码（connection 包同名常量）。
const (
	CodeInvalidPassword = connection.CodeInvalidPassword
	CodeAccountLocked   = connection.CodeAccountLocked

	// DefaultLockedWait 与服务端“连续失败 5 次锁定 15 分钟”口径一致；
	// 服务端 423 未带 Retry-After 时用它给出可重试时间。
	DefaultLockedWait = 15 * time.Minute
)

// Pause 是一次后台认证暂停。
type Pause struct {
	Code    string
	Message string
	Source  string
	Since   time.Time
	Until   time.Time // 零值表示直到凭据更新或用户明确重试
}

// RetryAfter 返回距离可重试的秒数；未设置 Until 时返回 0。
func (p Pause) RetryAfter(now time.Time) int {
	if p.Until.IsZero() {
		return 0
	}
	remaining := p.Until.Sub(now)
	if remaining <= 0 {
		return 0
	}
	return int((remaining + time.Second - 1) / time.Second)
}

// Record 是持久化的暂停记录；只含随机凭据版本，不含密码或密码摘要。
type Record struct {
	ServerURL         string    `json:"serverUrl"`
	CredentialVersion string    `json:"credentialVersion"`
	Code              string    `json:"code"`
	Message           string    `json:"message,omitempty"`
	Source            string    `json:"source,omitempty"`
	Since             time.Time `json:"since"`
	Until             time.Time `json:"until,omitempty"`
}

// Store 持久化最近一次暂停；Load 在无记录时返回零值。
type Store interface {
	Load() (Record, error)
	Save(Record) error
	Clear() error
}

// FileStore 把暂停记录写在一个 JSON 文件里；不保存任何凭据内容。
type FileStore struct {
	path string
	mu   sync.Mutex
}

// NewFileStore 创建基于文件的暂停存储。
func NewFileStore(path string) *FileStore {
	return &FileStore{path: path}
}

// Load 读取暂停记录；文件不存在时返回零值。
func (s *FileStore) Load() (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return Record{}, nil
	}
	if err != nil {
		return Record{}, fmt.Errorf("读取认证暂停记录失败：%w", err)
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, fmt.Errorf("解析认证暂停记录失败：%w", err)
	}
	return record, nil
}

// Save 原子写入暂停记录。
func (s *FileStore) Save(record Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化认证暂停记录失败：%w", err)
	}
	data = append(data, '\n')

	// 0o700/0o600 只在 POSIX 上生效；NTFS 不按权限位生成 ACL，
	// 文件访问权限取决于所在目录的 ACL，不能据此宣称「仅当前用户可读」。
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("创建认证暂停目录失败：%w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("写入认证暂停记录失败：%w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换认证暂停记录失败：%w", err)
	}
	return nil
}

// Clear 删除暂停记录；文件不存在视为成功。
func (s *FileStore) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("删除认证暂停记录失败：%w", err)
	}
	return nil
}

// Guard 是并发安全的后台认证闸门；零值不可用，请用 New 创建。
type Guard struct {
	mu      sync.Mutex
	logger  *slog.Logger
	now     func() time.Time
	store   Store
	version func() string

	loaded            bool
	pause             *Pause
	serverURL         string
	credentialVersion string
}

// New 创建闸门；store 为 nil 时只在进程内生效，credentialVersion 返回当前凭据的随机版本标识。
func New(logger *slog.Logger, store Store, credentialVersion func() string) *Guard {
	if logger == nil {
		logger = slog.Default()
	}
	if credentialVersion == nil {
		credentialVersion = func() string { return "" }
	}
	return &Guard{
		logger:  logger,
		now:     time.Now,
		store:   store,
		version: credentialVersion,
	}
}

// Check 返回该服务地址与凭据版本仍生效的暂停；nil 表示允许自动认证。
// 凭据版本变化、服务地址变化或锁定等待到期会自动解除暂停。source 用于诊断日志。
func (g *Guard) Check(serverURL, source string) *Pause {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	pause := g.activeLocked(serverURL)
	remaining := 0
	var snapshot *Pause
	if pause != nil {
		remaining = pause.RetryAfter(g.now())
		copied := *pause
		snapshot = &copied
	}
	credential := g.credentialVersion
	g.mu.Unlock()

	if snapshot == nil {
		return nil
	}
	g.logger.Debug("自动认证处于暂停，跳过请求",
		"source", source,
		"code", snapshot.Code,
		"credential", credential,
		"retryAfterSeconds", remaining,
		"pausedAt", snapshot.Since.UTC().Format(time.RFC3339),
	)
	return snapshot
}

// Pause 只读返回当前暂停快照，用于状态汇总与界面展示，不写日志。
func (g *Guard) Pause(serverURL string) *Pause {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	pause := g.activeLocked(serverURL)
	if pause == nil {
		return nil
	}
	copied := *pause
	return &copied
}

// Failed 记录一次后台认证失败；仅 invalid_password 与 account_locked 生效。
// message、retryAfterSeconds 取服务端响应，不包含密码或令牌。
func (g *Guard) Failed(serverURL, source, code, message string, retryAfterSeconds int) {
	if g == nil {
		return
	}
	switch code {
	case CodeInvalidPassword, CodeAccountLocked:
	default:
		return
	}

	g.mu.Lock()
	if !g.loaded {
		g.loadLocked()
	}
	now := g.now()
	server := normalizeServerURL(serverURL)
	credential := g.version()
	if code == CodeAccountLocked && g.pause != nil && g.serverURL == server &&
		g.credentialVersion == credential &&
		!g.pause.Until.IsZero() && g.pause.Until.After(now) {
		// 锁定期内用户重试仍收到 423：保留原可重试时间，避免每次重试都把等待往后推。
		g.pause.Source = source
		g.pause.Message = message
		until := g.pause.Until
		g.persistLocked()
		g.mu.Unlock()
		g.logger.Warn("后台认证仍被服务端锁定，保持原等待时间",
			"source", source, "code", code, "credential", credential,
			"at", now.UTC().Format(time.RFC3339),
			"retryAt", until.UTC().Format(time.RFC3339),
		)
		return
	}

	pause := &Pause{Code: code, Message: message, Source: source, Since: now}
	if code == CodeAccountLocked {
		wait := DefaultLockedWait
		if retryAfterSeconds > 0 {
			wait = time.Duration(retryAfterSeconds) * time.Second
		}
		pause.Until = now.Add(wait)
	}
	g.pause = pause
	g.serverURL = server
	g.credentialVersion = credential
	g.persistLocked()
	g.mu.Unlock()

	attrs := []any{
		"source", source,
		"code", code,
		"credential", credential,
		"at", now.UTC().Format(time.RFC3339),
	}
	if !pause.Until.IsZero() {
		attrs = append(attrs, "retryAt", pause.Until.UTC().Format(time.RFC3339))
	}
	g.logger.Warn("后台认证失败，暂停使用该凭据版本自动登录", attrs...)
}

// Succeeded 在服务地址与凭据版本一致时清除暂停；其他版本的成功不影响暂停。
func (g *Guard) Succeeded(serverURL, source string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	if !g.loaded {
		g.loadLocked()
	}
	matches := g.pause != nil && g.serverURL == normalizeServerURL(serverURL) &&
		g.credentialVersion == g.version()
	if matches {
		g.clearLocked("auth.succeeded", source)
	}
	g.mu.Unlock()
}

// Clear 无条件解除暂停：凭据已更新或用户明确选择重试。
func (g *Guard) Clear(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	had := g.pause != nil
	g.loaded = true
	g.pause = nil
	g.serverURL = ""
	g.credentialVersion = ""
	if g.store != nil {
		if err := g.store.Clear(); err != nil {
			g.logger.Warn("清除认证暂停记录失败", "reason", reason, "err", err)
		}
	}
	g.mu.Unlock()
	if had {
		g.logger.Info("解除认证暂停", "reason", reason,
			"at", g.now().UTC().Format(time.RFC3339))
	}
}

// ClearUninitialized 只解除 invalid_password 暂停，用于“服务端未初始化”误判的纠正：
// 服务端没有 owner 时 /auth/login 一律 401，据此登记的凭据错误不成立。
// account_locked 与其他状态不受影响，真实密码错误的暂停仍需凭据更新或显式重试。
func (g *Guard) ClearUninitialized(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded {
		g.loadLocked()
	}
	if g.pause == nil || g.pause.Code != CodeInvalidPassword {
		return
	}
	g.clearLocked(reason, "")
}

// loadLocked 需要持有 g.mu；进程启动后首次访问时恢复上次的暂停。
func (g *Guard) loadLocked() {
	g.loaded = true
	if g.store == nil {
		return
	}
	record, err := g.store.Load()
	if err != nil {
		g.logger.Warn("读取认证暂停记录失败，按无暂停处理", "err", err)
		return
	}
	if record.Code == "" {
		return
	}
	g.pause = &Pause{
		Code:    record.Code,
		Message: record.Message,
		Source:  record.Source,
		Since:   record.Since,
		Until:   record.Until,
	}
	g.serverURL = record.ServerURL
	g.credentialVersion = record.CredentialVersion
	g.logger.Info("恢复上次后台认证暂停",
		"code", record.Code,
		"credential", record.CredentialVersion,
		"server", record.ServerURL,
		"pausedAt", record.Since.UTC().Format(time.RFC3339),
	)
}

// persistLocked 需要持有 g.mu；把当前暂停写入 store，失败只记日志不影响内存态。
func (g *Guard) persistLocked() {
	if g.store == nil || g.pause == nil {
		return
	}
	record := Record{
		ServerURL:         g.serverURL,
		CredentialVersion: g.credentialVersion,
		Code:              g.pause.Code,
		Message:           g.pause.Message,
		Source:            g.pause.Source,
		Since:             g.pause.Since,
		Until:             g.pause.Until,
	}
	if err := g.store.Save(record); err != nil {
		g.logger.Warn("保存认证暂停记录失败", "code", record.Code, "err", err)
	}
}

// activeLocked 需要持有 g.mu；返回仍生效的暂停，并清理过期或凭据版本不符的暂停。
func (g *Guard) activeLocked(serverURL string) *Pause {
	if !g.loaded {
		g.loadLocked()
	}
	if g.pause == nil {
		return nil
	}
	if g.credentialVersion != g.version() {
		// 凭据已更新：旧凭据版本的暂停不再适用。
		g.clearLocked("credential.changed", "")
		return nil
	}
	if g.serverURL != normalizeServerURL(serverURL) {
		// 服务地址变化：暂停只对原服务地址的该凭据版本生效。
		g.clearLocked("server.changed", "")
		return nil
	}
	if !g.pause.Until.IsZero() && !g.now().Before(g.pause.Until) {
		g.clearLocked("lock.expired", "")
		return nil
	}
	return g.pause
}

// clearLocked 需要持有 g.mu；同时清理内存态与持久化记录。
func (g *Guard) clearLocked(reason, source string) {
	pause := g.pause
	g.pause = nil
	g.serverURL = ""
	g.credentialVersion = ""
	if g.store != nil {
		if err := g.store.Clear(); err != nil {
			g.logger.Warn("清除认证暂停记录失败", "reason", reason, "err", err)
		}
	}
	attrs := []any{"reason", reason, "at", g.now().UTC().Format(time.RFC3339)}
	if source != "" {
		attrs = append(attrs, "source", source)
	}
	if pause != nil {
		attrs = append(attrs, "code", pause.Code)
	}
	g.logger.Info("解除认证暂停", attrs...)
}

// normalizeServerURL 与服务地址保存口径一致；无法规范化时退回去空白与原样。
func normalizeServerURL(raw string) string {
	if normalized, err := connection.NormalizeServerURL(raw); err == nil {
		return normalized
	}
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}
