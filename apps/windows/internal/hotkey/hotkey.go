// Package hotkey 解析并规范化全局快捷键文本，供 RegisterHotKey 使用。
package hotkey

import (
	"fmt"
	"strconv"
	"strings"
)

// Windows RegisterHotKey 修饰键常量（x/sys/windows 未导出）。
const (
	ModAlt      = 0x0001
	ModControl  = 0x0002
	ModShift    = 0x0004
	ModWin      = 0x0008
	ModNoRepeat = 0x4000
)

// 虚拟键码来自 WinUser.h。
const (
	vkBack      = 0x08
	vkTab       = 0x09
	vkReturn    = 0x0D
	vkEscape    = 0x1B
	vkSpace     = 0x20
	vkPrior     = 0x21
	vkNext      = 0x22
	vkEnd       = 0x23
	vkHome      = 0x24
	vkLeft      = 0x25
	vkUp        = 0x26
	vkRight     = 0x27
	vkDown      = 0x28
	vkInsert    = 0x2D
	vkDelete    = 0x2E
	vkF1        = 0x70
	vkOem1      = 0xBA
	vkOemPlus   = 0xBB
	vkOemComma  = 0xBC
	vkOemMinus  = 0xBD
	vkOemPeriod = 0xBE
	vkOem2      = 0xBF
	vkOem3      = 0xC0
	vkOem4      = 0xDB
	vkOem5      = 0xDC
	vkOem6      = 0xDD
	vkOem7      = 0xDE
)

// Default 是 PRD FR-04 规定的默认快捷键。
const Default = "Ctrl+Alt+Space"

// Spec 是可注册的快捷键。
type Spec struct {
	Modifiers  uint32
	VirtualKey uint32
	// Text 是规范化后的文本，例如 Ctrl+Alt+Space。
	Text string
}

// Parse 解析 "Ctrl+Alt+Space" 这类文本。必须至少包含一个修饰键。
func Parse(raw string) (Spec, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Spec{}, fmt.Errorf("快捷键不能为空")
	}

	parts := strings.Split(raw, "+")
	var modifiers uint32
	var keyPart string
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return Spec{}, fmt.Errorf("快捷键格式错误：%q", raw)
		}
		switch strings.ToLower(name) {
		case "ctrl", "control":
			modifiers |= ModControl
		case "alt":
			modifiers |= ModAlt
		case "shift":
			modifiers |= ModShift
		case "win", "super", "meta":
			modifiers |= ModWin
		default:
			if keyPart != "" {
				return Spec{}, fmt.Errorf("快捷键只能包含一个主键：%q", raw)
			}
			keyPart = name
		}
	}
	if keyPart == "" {
		return Spec{}, fmt.Errorf("快捷键缺少主键：%q", raw)
	}
	if modifiers == 0 {
		return Spec{}, fmt.Errorf("快捷键至少需要一个修饰键：%q", raw)
	}

	vk, display, ok := virtualKey(keyPart)
	if !ok {
		return Spec{}, fmt.Errorf("不支持的快捷键主键：%q", keyPart)
	}

	return Spec{
		Modifiers:  modifiers,
		VirtualKey: vk,
		Text:       format(modifiers, display),
	}, nil
}

func format(modifiers uint32, key string) string {
	parts := make([]string, 0, 4)
	if modifiers&ModControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if modifiers&ModAlt != 0 {
		parts = append(parts, "Alt")
	}
	if modifiers&ModShift != 0 {
		parts = append(parts, "Shift")
	}
	if modifiers&ModWin != 0 {
		parts = append(parts, "Win")
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

func virtualKey(name string) (uint32, string, bool) {
	upper := strings.ToUpper(strings.TrimSpace(name))

	if len(upper) == 1 {
		switch {
		case upper[0] >= 'A' && upper[0] <= 'Z':
			return uint32(upper[0]), upper, true
		case upper[0] >= '0' && upper[0] <= '9':
			return uint32(upper[0]), upper, true
		}
	}

	if strings.HasPrefix(upper, "F") {
		if n, err := strconv.Atoi(upper[1:]); err == nil && n >= 1 && n <= 24 {
			return uint32(vkF1) + uint32(n-1), upper, true
		}
	}

	named := map[string]struct {
		vk      uint32
		display string
	}{
		"SPACE":     {vkSpace, "Space"},
		"ENTER":     {vkReturn, "Enter"},
		"RETURN":    {vkReturn, "Enter"},
		"TAB":       {vkTab, "Tab"},
		"ESC":       {vkEscape, "Esc"},
		"ESCAPE":    {vkEscape, "Esc"},
		"BACKSPACE": {vkBack, "Backspace"},
		"DELETE":    {vkDelete, "Delete"},
		"DEL":       {vkDelete, "Delete"},
		"INSERT":    {vkInsert, "Insert"},
		"INS":       {vkInsert, "Insert"},
		"HOME":      {vkHome, "Home"},
		"END":       {vkEnd, "End"},
		"PAGEUP":    {vkPrior, "PageUp"},
		"PGUP":      {vkPrior, "PageUp"},
		"PAGEDOWN":  {vkNext, "PageDown"},
		"PGDN":      {vkNext, "PageDown"},
		"UP":        {vkUp, "Up"},
		"DOWN":      {vkDown, "Down"},
		"LEFT":      {vkLeft, "Left"},
		"RIGHT":     {vkRight, "Right"},
		"-":         {vkOemMinus, "-"},
		"MINUS":     {vkOemMinus, "-"},
		"=":         {vkOemPlus, "="},
		"PLUS":      {vkOemPlus, "="},
		"[":         {vkOem4, "["},
		"LBRACKET":  {vkOem4, "["},
		"]":         {vkOem6, "]"},
		"RBRACKET":  {vkOem6, "]"},
		"\\":        {vkOem5, "\\"},
		"BACKSLASH": {vkOem5, "\\"},
		";":         {vkOem1, ";"},
		"SEMICOLON": {vkOem1, ";"},
		"'":         {vkOem7, "'"},
		"QUOTE":     {vkOem7, "'"},
		",":         {vkOemComma, ","},
		"COMMA":     {vkOemComma, ","},
		".":         {vkOemPeriod, "."},
		"PERIOD":    {vkOemPeriod, "."},
		"/":         {vkOem2, "/"},
		"SLASH":     {vkOem2, "/"},
		"`":         {vkOem3, "`"},
		"BACKTICK":  {vkOem3, "`"},
	}
	if entry, ok := named[upper]; ok {
		return entry.vk, entry.display, true
	}
	return 0, "", false
}
