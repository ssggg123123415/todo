//go:build windows

// Package autostart 通过 HKCU Run 键管理开机自启（PRD FR-06）。
package autostart

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	runKey    = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName = "TodoWindowsClient"
)

const autostartFlag = "--autostart"

// CommandLine 返回写入注册表的启动命令。路径带空格时使用引号。
func CommandLine(exePath string) string {
	return `"` + strings.TrimSpace(exePath) + `" ` + autostartFlag
}

// Enable 写入/覆盖开机自启项。
func Enable(exePath string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开开机自启注册表项失败：%w", err)
	}
	defer key.Close()
	if err := key.SetStringValue(valueName, CommandLine(exePath)); err != nil {
		return fmt.Errorf("写入开机自启失败：%w", err)
	}
	return nil
}

// Disable 删除开机自启项；本来不存在时视为成功。
func Disable() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("打开开机自启注册表项失败：%w", err)
	}
	defer key.Close()
	if err := key.DeleteValue(valueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("删除开机自启失败：%w", err)
	}
	return nil
}

// Enabled 报告当前注册表是否存在开机自启项。
func Enabled() (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("打开开机自启注册表项失败：%w", err)
	}
	defer key.Close()
	if _, _, err := key.GetStringValue(valueName); err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("读取开机自启失败：%w", err)
	}
	return true, nil
}
