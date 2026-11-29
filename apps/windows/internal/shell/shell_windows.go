//go:build windows

// Package shell 实现 Windows 托盘、托盘菜单、全局热键与单实例参数转交。
package shell

import (
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"todo/windows/internal/hotkey"
	"todo/windows/internal/messages"
	"todo/windows/internal/win32"
)

const (
	windowClass = "TodoWindowsClientTray"

	trayCallbackMessage = win32.WMApp + 1
	shellWakeMessage    = win32.WMApp + 2

	menuShow      = 1001
	menuCapture   = 1002
	menuAutostart = 1003
	menuSettings  = 1004
	menuQuit      = 1005

	hotkeyID = 1
	trayUID  = 1
)

var (
	shellsMu sync.Mutex
	shells   = map[windows.Handle]*Shell{}
	// 回调必须长期存活，不能在每次创建窗口时重新分配。
	wndProcCallback = windows.NewCallback(wndProc)
)

// Options 是托盘壳层的回调集合。
type Options struct {
	InstanceID string
	Hotkey     hotkey.Spec
	// StatusText 返回当前同步摘要，用于托盘 tooltip 与菜单状态行。
	StatusText func() string
	// AutostartEnabled 返回当前开机自启状态，用于菜单勾选。
	AutostartEnabled func() bool

	OnShow              func()
	OnCapture           func()
	OnSettings          func()
	OnQuit              func()
	OnAutostartToggle   func(enabled bool) error
	OnSecondInstance    func(args []string)
	OnHotkey            func()
	OnNotificationClick func()
}

// Shell 是托盘壳层实例。
type Shell struct {
	opts     Options
	hwnd     windows.Handle
	threadID uint32

	commands chan func()
	ready    chan error
	done     chan struct{}

	mu            sync.Mutex
	status        string
	trayAvailable bool
	hotkeySpec    hotkey.Spec
	hotkeyText    string
	hotkeyErr     error
	stopped       bool

	taskbarCreated uint32
}

// Start 启动托盘线程并等待初始化完成。
func Start(opts Options) (*Shell, error) {
	if opts.InstanceID == "" {
		return nil, errors.New("单实例标识不能为空")
	}
	s := &Shell{
		opts:     opts,
		commands: make(chan func(), 64),
		ready:    make(chan error, 1),
		done:     make(chan struct{}),
		status:   statusFrom(opts),
	}
	go s.run()

	select {
	case err := <-s.ready:
		if err != nil {
			return nil, err
		}
		return s, nil
	case <-time.After(5 * time.Second):
		return nil, errors.New("托盘初始化超时")
	}
}

func statusFrom(opts Options) string {
	if opts.StatusText != nil {
		return opts.StatusText()
	}
	return ""
}

func (s *Shell) run() {
	runtime.LockOSThread()
	s.threadID = windows.GetCurrentThreadId()
	s.taskbarCreated = win32.RegisterWindowMessage("TaskbarCreated")

	if err := s.createWindow(); err != nil {
		s.ready <- err
		return
	}

	s.mu.Lock()
	s.hotkeySpec = s.opts.Hotkey
	s.hotkeyText = s.opts.Hotkey.Text
	s.mu.Unlock()

	if err := s.registerHotkey(s.opts.Hotkey); err != nil {
		s.mu.Lock()
		s.hotkeyErr = err
		s.mu.Unlock()
	}

	if err := s.addTray(); err != nil {
		s.mu.Lock()
		s.trayAvailable = false
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		s.trayAvailable = true
		s.mu.Unlock()
	}

	s.ready <- nil
	s.messageLoop()
}

func (s *Shell) createWindow() error {
	className, err := windows.UTF16PtrFromString(windowClass)
	if err != nil {
		return err
	}
	instance := win32.ModuleHandle()
	icon := win32.LoadIcon(0, win32.IDIApplication)
	cursor := win32.LoadCursor(0, win32.IDCArrow)

	class := win32.WndClassEx{
		Style:         0,
		LpfnWndProc:   wndProcCallback,
		HInstance:     instance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
		HIconSm:       icon,
	}
	if _, err := win32.RegisterClassEx(&class); err != nil {
		// 同类名已注册（例如热重启）时继续复用。
	}

	hwnd, err := win32.CreateWindowEx(0, windowClass, s.opts.InstanceID, 0, 0, 0, 0, 0, 0, 0, instance)
	if err != nil {
		return err
	}
	s.hwnd = hwnd

	shellsMu.Lock()
	shells[hwnd] = s
	shellsMu.Unlock()
	return nil
}

func (s *Shell) messageLoop() {
	var message win32.Msg
	for {
		result := win32.GetMessage(&message)
		if result == 0 || result == -1 {
			break
		}
		if message.Message == shellWakeMessage {
			s.drainCommands()
			continue
		}
		win32.TranslateMessage(&message)
		win32.DispatchMessage(&message)
	}

	shellsMu.Lock()
	delete(shells, s.hwnd)
	shellsMu.Unlock()
	close(s.done)
}

func (s *Shell) drainCommands() {
	for {
		select {
		case fn := <-s.commands:
			fn()
		default:
			return
		}
	}
}

func (s *Shell) post(fn func()) {
	if s == nil || fn == nil {
		return
	}
	select {
	case <-s.done:
		return
	default:
	}
	s.commands <- fn
	_ = win32.PostThreadMessage(s.threadID, shellWakeMessage, 0, 0)
}

func (s *Shell) addTray() error {
	data := s.baseTrayData()
	data.UFlags = win32.NIFMessage | win32.NIFIcon | win32.NIFTIP
	data.UCallbackMessage = trayCallbackMessage
	data.HIcon = win32.LoadIcon(0, win32.IDIApplication)
	win32.CopyUTF16(data.SzTip[:], messages.Text(messages.TrayTooltip, s.currentStatus()))
	return win32.ShellNotifyIcon(win32.NIMAdd, &data)
}

func (s *Shell) removeTray() {
	if s.hwnd == 0 {
		return
	}
	data := s.baseTrayData()
	_ = win32.ShellNotifyIcon(win32.NIMDelete, &data)
}

func (s *Shell) baseTrayData() win32.NotifyIconData {
	return win32.NotifyIconData{
		HWnd: s.hwnd,
		UID:  trayUID,
	}
}

func (s *Shell) updateTrayTip() {
	s.mu.Lock()
	available := s.trayAvailable
	status := s.status
	s.mu.Unlock()
	if !available {
		return
	}
	data := s.baseTrayData()
	data.UFlags = win32.NIFTIP
	win32.CopyUTF16(data.SzTip[:], messages.Text(messages.TrayTooltip, status))
	_ = win32.ShellNotifyIcon(win32.NIMModify, &data)
}

func (s *Shell) showBalloon(title, text string, kind uint32) error {
	s.mu.Lock()
	available := s.trayAvailable
	s.mu.Unlock()
	if !available {
		return errors.New("系统通知不可用")
	}
	data := s.baseTrayData()
	data.UFlags = win32.NIFInfo
	win32.CopyUTF16(data.SzInfoTitle[:], title)
	win32.CopyUTF16(data.SzInfo[:], text)
	data.DwInfoFlags = kind
	return win32.ShellNotifyIcon(win32.NIMModify, &data)
}

func (s *Shell) showMenu() {
	menu := win32.CreatePopupMenu()
	if menu == 0 {
		return
	}
	defer win32.DestroyMenu(menu)

	_ = win32.AppendMenu(menu, win32.MFString|win32.MFGrayed, 0, messages.Text(messages.TrayStatus, s.currentStatus()))
	_ = win32.AppendMenu(menu, win32.MFSeparator, 0, "")
	_ = win32.AppendMenu(menu, win32.MFString, menuShow, messages.Text(messages.TrayOpen))
	_ = win32.AppendMenu(menu, win32.MFString, menuCapture, messages.Text(messages.TrayCapture))
	_ = win32.AppendMenu(menu, win32.MFSeparator, 0, "")
	autostartFlags := uint32(win32.MFString)
	if s.opts.AutostartEnabled != nil && s.opts.AutostartEnabled() {
		autostartFlags |= win32.MFChecked
	}
	_ = win32.AppendMenu(menu, autostartFlags, menuAutostart, messages.Text(messages.TrayAutostart))
	_ = win32.AppendMenu(menu, win32.MFString, menuSettings, messages.Text(messages.TraySettings))
	_ = win32.AppendMenu(menu, win32.MFSeparator, 0, "")
	_ = win32.AppendMenu(menu, win32.MFString, menuQuit, messages.Text(messages.TrayQuit))

	var point win32.Point
	if !win32.GetCursorPos(&point) {
		point = win32.Point{X: 0, Y: 0}
	}
	win32.SetForegroundWindow(s.hwnd)
	command := win32.TrackPopupMenu(menu, win32.TPMRightButton|win32.TPMReturnCmd|win32.TPMNonotify, point.X, point.Y, s.hwnd)
	_ = win32.PostMessage(s.hwnd, win32.WMNull, 0, 0)

	switch int32(command) {
	case menuShow:
		call(s.opts.OnShow)
	case menuCapture:
		call(s.opts.OnCapture)
	case menuSettings:
		call(s.opts.OnSettings)
	case menuAutostart:
		s.toggleAutostart()
	case menuQuit:
		call(s.opts.OnQuit)
	}
}

func (s *Shell) toggleAutostart() {
	enabled := s.opts.AutostartEnabled != nil && s.opts.AutostartEnabled()
	next := !enabled
	if s.opts.OnAutostartToggle != nil {
		if err := s.opts.OnAutostartToggle(next); err != nil {
			s.showBalloon(messages.Text(messages.AutostartFail), err.Error(), win32.NIIFError)
			return
		}
	}
	if next {
		s.showBalloon(messages.Text(messages.AutostartOnTitle), messages.Text(messages.AutostartOnText), win32.NIIFInfo)
	} else {
		s.showBalloon(messages.Text(messages.AutostartOffTitle), messages.Text(messages.AutostartOffText), win32.NIIFWarning)
	}
}

func (s *Shell) currentStatus() string {
	s.mu.Lock()
	status := s.status
	s.mu.Unlock()
	if status != "" {
		return status
	}
	return statusFrom(s.opts)
}

func (s *Shell) registerHotkey(spec hotkey.Spec) error {
	s.mu.Lock()
	previous := s.hotkeySpec
	s.mu.Unlock()

	if previous.VirtualKey != 0 {
		_ = win32.UnregisterHotKey(s.hwnd, hotkeyID)
	}
	err := win32.RegisterHotKey(s.hwnd, hotkeyID, spec.Modifiers|hotkey.ModNoRepeat, spec.VirtualKey)
	if err != nil {
		if previous.VirtualKey != 0 {
			_ = win32.RegisterHotKey(s.hwnd, hotkeyID, previous.Modifiers|hotkey.ModNoRepeat, previous.VirtualKey)
		}
		return err
	}

	s.mu.Lock()
	s.hotkeySpec = spec
	s.hotkeyText = spec.Text
	s.hotkeyErr = nil
	s.mu.Unlock()
	return nil
}

/* ---------- 公开 API ---------- */

// Stop 停止托盘线程并移除图标。
func (s *Shell) Stop() {
	if s == nil {
		return
	}
	s.post(func() {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return
		}
		s.stopped = true
		s.mu.Unlock()

		s.removeTray()
		if s.hwnd != 0 {
			win32.DestroyWindow(s.hwnd)
		}
	})
	if windows.GetCurrentThreadId() != s.threadID {
		select {
		case <-s.done:
		case <-time.After(2 * time.Second):
		}
	}
}

// ShowBalloon 显示托盘气泡提示，并返回系统是否接受。
func (s *Shell) ShowBalloon(title, text string, kind uint32) error {
	if s == nil {
		return errors.New("托盘未启动")
	}
	if windows.GetCurrentThreadId() == s.threadID {
		return s.showBalloon(title, text, kind)
	}
	result := make(chan error, 1)
	s.post(func() { result <- s.showBalloon(title, text, kind) })
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		return errors.New("显示系统通知超时")
	}
}

// SetStatus 更新托盘 tooltip 与菜单状态行。
func (s *Shell) SetStatus(text string) {
	s.post(func() {
		s.mu.Lock()
		s.status = text
		s.mu.Unlock()
		s.updateTrayTip()
	})
}

// SetHotkey 在托盘线程重新注册快捷键；失败时回退到旧快捷键。
func (s *Shell) SetHotkey(spec hotkey.Spec) error {
	if s == nil {
		return errors.New("托盘未启动")
	}
	if windows.GetCurrentThreadId() == s.threadID {
		return s.registerHotkey(spec)
	}

	result := make(chan error, 1)
	s.post(func() { result <- s.registerHotkey(spec) })
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		return errors.New("快捷键注册超时")
	}
}

// HotkeyError 返回启动时注册快捷键的错误。
func (s *Shell) HotkeyError() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hotkeyErr
}

// HotkeyText 返回当前已注册的快捷键文本。
func (s *Shell) HotkeyText() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hotkeyText
}

// TrayAvailable 报告托盘图标是否添加成功。
func (s *Shell) TrayAvailable() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trayAvailable
}

// NotifyExisting 把命令行参数转交给已运行实例；找不到窗口时返回 false。
func NotifyExisting(instanceID string, args []string) bool {
	hwnd := win32.FindWindow(windowClass, instanceID)
	if hwnd == 0 {
		return false
	}
	payload, err := json.Marshal(struct {
		Args []string `json:"args"`
	}{Args: args})
	if err != nil {
		return false
	}
	cds := win32.CopyDataStruct{
		DwData: 1,
		CbData: uint32(len(payload)),
		LpData: unsafe.Pointer(&payload[0]),
	}
	win32.SendMessage(hwnd, win32.WMCopyData, 0, uintptr(unsafe.Pointer(&cds)))
	return true
}

/* ---------- 窗口过程 ---------- */

func wndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	shellsMu.Lock()
	current := shells[windows.Handle(hwnd)]
	shellsMu.Unlock()
	if current == nil {
		return win32.DefWindowProc(windows.Handle(hwnd), uint32(message), wParam, lParam)
	}

	switch uint32(message) {
	case win32.WMClose:
		win32.DestroyWindow(windows.Handle(hwnd))
		return 0
	case win32.WMDestroy:
		current.removeTray()
		win32.PostQuitMessage(0)
		return 0
	case win32.WMHotKey:
		if wParam == hotkeyID {
			call(current.opts.OnHotkey)
		}
		return 0
	case win32.WMCommand:
		return 0
	case win32.WMCopyData:
		current.handleCopyData(lParam)
		return 1
	case trayCallbackMessage:
		mouse := uint32(lParam) & 0xFFFF
		switch mouse {
		case win32.WMLeftButtonUp, win32.WMLeftButtonDblClk:
			call(current.opts.OnShow)
		case win32.WMRightButtonUp:
			current.showMenu()
		case win32.NINBalloonUserClick:
			call(current.opts.OnNotificationClick)
		}
		return 0
	}

	if uint32(message) == current.taskbarCreated {
		err := current.addTray()
		current.mu.Lock()
		current.trayAvailable = err == nil
		current.mu.Unlock()
		return 0
	}
	return win32.DefWindowProc(windows.Handle(hwnd), uint32(message), wParam, lParam)
}

func (s *Shell) handleCopyData(lParam uintptr) {
	data := (*win32.CopyDataStruct)(win32.PointerFromUintptr(lParam))
	if data == nil || data.CbData == 0 || data.LpData == nil || data.CbData > 64*1024 {
		return
	}
	raw := unsafe.Slice((*byte)(data.LpData), data.CbData)
	var payload struct {
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		payload.Args = nil
	}
	callArgs(s.opts.OnSecondInstance, payload.Args)
}

func call(fn func()) {
	if fn != nil {
		fn()
	}
}

func callArgs(fn func([]string), args []string) {
	if fn != nil {
		fn(args)
	}
}
