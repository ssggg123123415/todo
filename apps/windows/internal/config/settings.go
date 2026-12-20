// Package config 负责 Windows 客户端的本地设置（服务地址、开机自启、快捷键等）。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"todo/windows/internal/hotkey"
)

const (
	// DefaultBasePath 对应 D-7 §1.2 的壳层注入 basePath。
	DefaultBasePath = "/app"
	DefaultLocale   = "zh-CN"
)

// Settings 是客户端本地设置。密码不在此结构中，由 credentials 包用 DPAPI 保存。
type Settings struct {
	ServerURL       string   `json:"serverUrl"`
	Autostart       bool     `json:"autostart"`
	Hotkey          string   `json:"hotkey"`
	BasePath        string   `json:"basePath"`
	Locale          string   `json:"locale"`
	Timezone        string   `json:"timezone"`
	CaptureDraft    string   `json:"captureDraft"`
	TrayHintShown   bool     `json:"trayHintShown"`
	ConsumedNotices []string `json:"consumedNotices"`
	// DeviceUnbound 表示用户已在该设备上确认解绑；为 true 时同步引擎不得自动登录/绑定。
	DeviceUnbound bool `json:"deviceUnbound"`
}

type diskSettings struct {
	ServerURL       string   `json:"serverUrl"`
	Autostart       *bool    `json:"autostart"`
	Hotkey          string   `json:"hotkey"`
	BasePath        string   `json:"basePath"`
	Locale          string   `json:"locale"`
	Timezone        string   `json:"timezone"`
	CaptureDraft    string   `json:"captureDraft"`
	TrayHintShown   bool     `json:"trayHintShown"`
	ConsumedNotices []string `json:"consumedNotices"`
	DeviceUnbound   bool     `json:"deviceUnbound"`
}

// Defaults 返回首次启动设置：开机自启默认开启（PRD FR-06）。
func Defaults() Settings {
	return Settings{
		Autostart: true,
		Hotkey:    hotkey.Default,
		BasePath:  DefaultBasePath,
		Locale:    DefaultLocale,
	}
}

// Store 是并发安全的设置存储。
type Store struct {
	mu       sync.Mutex
	path     string
	settings Settings
}

// Open 读取设置；文件不存在时写入默认值。损坏文件会重命名为 .bad 后回落默认值。
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建设置目录失败：%w", err)
	}

	store := &Store{
		path:     filepath.Join(dir, "settings.json"),
		settings: Defaults(),
	}

	data, err := os.ReadFile(store.path)
	switch {
	case err == nil:
		var disk diskSettings
		if jsonErr := json.Unmarshal(data, &disk); jsonErr != nil {
			_ = os.Rename(store.path, store.path+".bad")
			store.settings = Defaults()
			if saveErr := store.saveLocked(); saveErr != nil {
				return nil, saveErr
			}
			return store, nil
		}
		store.settings = fromDisk(disk)
	case errors.Is(err, os.ErrNotExist):
		if saveErr := store.saveLocked(); saveErr != nil {
			return nil, saveErr
		}
	default:
		return nil, fmt.Errorf("读取设置失败：%w", err)
	}

	store.settings.normalize()
	return store, nil
}

func fromDisk(disk diskSettings) Settings {
	settings := Settings{
		ServerURL:       strings.TrimSpace(disk.ServerURL),
		Autostart:       true,
		Hotkey:          disk.Hotkey,
		BasePath:        disk.BasePath,
		Locale:          disk.Locale,
		Timezone:        strings.TrimSpace(disk.Timezone),
		CaptureDraft:    disk.CaptureDraft,
		TrayHintShown:   disk.TrayHintShown,
		ConsumedNotices: append([]string(nil), disk.ConsumedNotices...),
		DeviceUnbound:   disk.DeviceUnbound,
	}
	if disk.Autostart != nil {
		settings.Autostart = *disk.Autostart
	}
	return settings
}

func (s *Settings) normalize() {
	s.ServerURL = strings.TrimRight(strings.TrimSpace(s.ServerURL), "/")
	if base, err := NormalizeBasePath(s.BasePath); err == nil {
		s.BasePath = base
	} else {
		s.BasePath = DefaultBasePath
	}
	if spec, err := hotkey.Parse(s.Hotkey); err == nil {
		s.Hotkey = spec.Text
	} else {
		s.Hotkey = hotkey.Default
	}
	if strings.TrimSpace(s.Locale) == "" {
		s.Locale = DefaultLocale
	}
	s.ConsumedNotices = dedupe(s.ConsumedNotices)
}

// NormalizeBasePath 规范 basePath：必须以 / 开头、无 ..、无查询/片段。
func NormalizeBasePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultBasePath, nil
	}
	if strings.ContainsAny(raw, "?#\\ \t\r\n") {
		return "", fmt.Errorf("basePath 包含非法字符")
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == ".." {
			return "", fmt.Errorf("basePath 不允许包含 ..")
		}
	}
	if !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	cleaned := path.Clean(raw)
	if cleaned == "/" || cleaned == "." {
		return "", fmt.Errorf("basePath 不能为根路径")
	}
	return cleaned, nil
}

func dedupe(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

// Snapshot 返回设置的深拷贝。
func (s *Store) Snapshot() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.clone()
}

func (s Settings) clone() Settings {
	s.ConsumedNotices = append([]string(nil), s.ConsumedNotices...)
	return s
}

// Update 在锁内修改并持久化设置。
func (s *Store) Update(fn func(*Settings) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.settings.clone()
	if err := fn(&next); err != nil {
		return err
	}
	next.normalize()
	if err := writeSettings(s.path, next); err != nil {
		return err
	}
	s.settings = next
	return nil
}

func (s *Store) saveLocked() error {
	return writeSettings(s.path, s.settings)
}

func writeSettings(pathName string, settings Settings) error {
	disk := diskSettings{
		ServerURL:       settings.ServerURL,
		Autostart:       &settings.Autostart,
		Hotkey:          settings.Hotkey,
		BasePath:        settings.BasePath,
		Locale:          settings.Locale,
		Timezone:        settings.Timezone,
		CaptureDraft:    settings.CaptureDraft,
		TrayHintShown:   settings.TrayHintShown,
		ConsumedNotices: settings.ConsumedNotices,
		DeviceUnbound:   settings.DeviceUnbound,
	}
	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化设置失败：%w", err)
	}
	data = append(data, '\n')

	tmp := pathName + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("写入设置失败：%w", err)
	}
	if err := os.Rename(tmp, pathName); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换设置文件失败：%w", err)
	}
	return nil
}

// SetConnection 保存服务地址；密码由 credentials 包单独保存。
func (s *Store) SetConnection(serverURL string) error {
	return s.Update(func(settings *Settings) error {
		settings.ServerURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
		return nil
	})
}

// SetAutostart 保存开机自启开关。
func (s *Store) SetAutostart(enabled bool) error {
	return s.Update(func(settings *Settings) error {
		settings.Autostart = enabled
		return nil
	})
}

// SetHotkey 校验并保存快捷键，写入规范化文本。
func (s *Store) SetHotkey(text string) error {
	spec, err := hotkey.Parse(text)
	if err != nil {
		return err
	}
	return s.Update(func(settings *Settings) error {
		settings.Hotkey = spec.Text
		return nil
	})
}

// SetTimezone 保存服务端返回的 IANA 时区。
func (s *Store) SetTimezone(timezone string) error {
	return s.Update(func(settings *Settings) error {
		settings.Timezone = strings.TrimSpace(timezone)
		return nil
	})
}

// CaptureDraft 返回跨重启保留的快速捕获单草稿（AC-FR04-11）。
func (s *Store) CaptureDraft() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.CaptureDraft
}

// SetCaptureDraft 保存快速捕获草稿，保留原始换行与空白。
func (s *Store) SetCaptureDraft(text string) error {
	return s.Update(func(settings *Settings) error {
		settings.CaptureDraft = text
		return nil
	})
}

// ClearCaptureDraft 清空快速捕获草稿。
func (s *Store) ClearCaptureDraft() error {
	return s.Update(func(settings *Settings) error {
		settings.CaptureDraft = ""
		return nil
	})
}

// SetDeviceUnbound 持久化解绑态：true 时同步引擎不得自动登录/绑定，直到用户显式重新绑定。
func (s *Store) SetDeviceUnbound(unbound bool) error {
	return s.Update(func(settings *Settings) error {
		settings.DeviceUnbound = unbound
		return nil
	})
}

// MarkTrayHintShown 记录“已提示最小化到托盘”，避免每次关闭窗口都弹提示。
func (s *Store) MarkTrayHintShown() error {
	return s.Update(func(settings *Settings) error {
		settings.TrayHintShown = true
		return nil
	})
}

// ConsumeNotice 消费一次性 notice；首次返回 true，重复返回 false（D-7 §2.6）。
func (s *Store) ConsumeNotice(noticeID string) (bool, error) {
	noticeID = strings.TrimSpace(noticeID)
	if noticeID == "" {
		return false, fmt.Errorf("noticeId 不能为空")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.settings.ConsumedNotices {
		if id == noticeID {
			return false, nil
		}
	}

	next := s.settings.clone()
	next.ConsumedNotices = append(next.ConsumedNotices, noticeID)
	if err := writeSettings(s.path, next); err != nil {
		return false, err
	}
	s.settings = next
	return true, nil
}

// NoticeConsumed 查询一次性 notice 是否已消费。
func (s *Store) NoticeConsumed(noticeID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.settings.ConsumedNotices {
		if id == noticeID {
			return true
		}
	}
	return false
}

// Path 返回设置文件路径，便于日志与排查。
func (s *Store) Path() string {
	return s.path
}
