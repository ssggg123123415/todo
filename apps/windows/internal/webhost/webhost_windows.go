//go:build windows

// Package webhost 创建 WebView2 宿主窗口，承载内嵌 Web 前端并转发 D-7 桥消息。
package webhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"todo/windows/internal/win32"
)

const (
	windowClass    = "TodoWindowsClientMain"
	wmHostDispatch = win32.WMApp + 20
	minWidth       = 900
	minHeight      = 600
)

var (
	hostsMu     sync.Mutex
	hosts       = map[windows.Handle]*WebHost{}
	hostWndProc = windows.NewCallback(mainWndProc)
)

// Options 是主窗口创建参数。
type Options struct {
	Title          string
	Width          int32
	Height         int32
	Style          uintptr
	ExStyle        uintptr
	StartHidden    bool
	Debug          bool
	WebViewDataDir string
	OnMessage      func(string)
}

// WebHost 是主窗口与 WebView2 控制器。
type WebHost struct {
	opts     Options
	hwnd     windows.Handle
	threadID uint32
	chromium *edge.Chromium

	dispatchMu sync.Mutex
	dispatchq  []func()

	onMessageMu sync.Mutex
	onMessage   func(string)

	onCloseMu sync.Mutex
	onClose   func()

	hideOnClose atomic.Bool
	quitting    atomic.Bool
	running     atomic.Bool

	done chan struct{}
}

// New 在主 goroutine 创建窗口与 WebView2。调用方需在 Run 之前调用 Load。
func New(opts Options) (*WebHost, error) {
	runtime.LockOSThread()

	if opts.Width <= 0 {
		opts.Width = 1120
	}
	if opts.Height <= 0 {
		opts.Height = 760
	}
	host := &WebHost{
		opts:      opts,
		threadID:  windows.GetCurrentThreadId(),
		onMessage: opts.OnMessage,
		done:      make(chan struct{}),
	}
	if err := host.createWindow(); err != nil {
		return nil, err
	}

	chromium := edge.NewChromium()
	chromium.DataPath = opts.WebViewDataDir
	chromium.MessageCallback = host.handleMessage
	chromium.SetPermission(edge.CoreWebView2PermissionKindClipboardRead, edge.CoreWebView2PermissionStateAllow)
	host.chromium = chromium

	if !chromium.Embed(uintptr(host.hwnd)) {
		win32.DestroyWindow(host.hwnd)
		return nil, errors.New("WebView2 初始化失败，请确认已安装 WebView2 Runtime")
	}
	chromium.Resize()

	// WebView2 158 下控制器创建后子窗口可能保持隐藏（IsWindowVisible=false）。
	// 显式置为可见；父窗口是否显示仍由 StartHidden/托盘逻辑控制。
	if err := chromium.Show(); err != nil {
		win32.DestroyWindow(host.hwnd)
		return nil, fmt.Errorf("WebView2 控制器可见性设置失败：%w", err)
	}

	if settings, err := chromium.GetSettings(); err == nil && settings != nil {
		_ = settings.PutAreDevToolsEnabled(opts.Debug)
		_ = settings.PutAreDefaultContextMenusEnabled(opts.Debug)
		_ = settings.PutIsStatusBarEnabled(false)
	}
	if !opts.StartHidden {
		win32.ShowWindow(host.hwnd, win32.SWShow)
		win32.UpdateWindow(host.hwnd)
		win32.SetForegroundWindow(host.hwnd)
		chromium.Focus()
	}
	return host, nil
}

func (h *WebHost) createWindow() error {
	className, err := windows.UTF16PtrFromString(windowClass)
	if err != nil {
		return err
	}
	instance := win32.ModuleHandle()
	icon := win32.LoadIcon(0, win32.IDIApplication)
	cursor := win32.LoadCursor(0, win32.IDCArrow)

	class := win32.WndClassEx{
		LpfnWndProc:   hostWndProc,
		HInstance:     instance,
		HIcon:         icon,
		HCursor:       cursor,
		LpszClassName: className,
		HIconSm:       icon,
	}
	if _, err := win32.RegisterClassEx(&class); err != nil {
		// 已注册时继续。
	}

	style := h.opts.Style
	if style == 0 {
		style = win32.WSOverlappedWindow
	}
	hwnd, err := win32.CreateWindowEx(
		uint32(h.opts.ExStyle),
		windowClass,
		h.opts.Title,
		uint32(style),
		win32.CWUsedDefault,
		win32.CWUsedDefault,
		h.opts.Width,
		h.opts.Height,
		0,
		0,
		instance,
	)
	if err != nil {
		return err
	}
	h.hwnd = hwnd

	screenWidth := win32.GetSystemMetrics(win32.SMcxScreen)
	screenHeight := win32.GetSystemMetrics(win32.SMcyScreen)
	x := (screenWidth - h.opts.Width) / 2
	y := (screenHeight - h.opts.Height) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	win32.SetWindowPos(hwnd, 0, x, y, h.opts.Width, h.opts.Height, win32.SWPNoZOrder|win32.SWPNoActivate)
	win32.SendMessage(hwnd, win32.WMSetIcon, win32.IconBig, uintptr(icon))
	win32.SendMessage(hwnd, win32.WMSetIcon, win32.IconSmall, uintptr(icon))

	hostsMu.Lock()
	hosts[hwnd] = h
	hostsMu.Unlock()
	return nil
}

// Load 注入桥 shim 并导航到本地前端。必须在 UI 线程、Run 之前调用。
func (h *WebHost) Load(url, script string) {
	if h.chromium == nil {
		return
	}
	if script != "" {
		h.chromium.Init(script)
	}
	if url != "" {
		h.chromium.Navigate(url)
	}
}

// Run 运行 Windows 消息循环，阻塞直到窗口销毁。
func (h *WebHost) Run() {
	h.running.Store(true)
	var message win32.Msg
	for {
		result := win32.GetMessage(&message)
		if result == 0 || result == -1 {
			break
		}
		if message.Message == wmHostDispatch {
			h.drainDispatch()
			continue
		}
		win32.TranslateMessage(&message)
		win32.DispatchMessage(&message)
	}

	hostsMu.Lock()
	delete(hosts, h.hwnd)
	hostsMu.Unlock()
	close(h.done)
}

func (h *WebHost) drainDispatch() {
	h.dispatchMu.Lock()
	queue := append([]func(){}, h.dispatchq...)
	h.dispatchq = h.dispatchq[:0]
	h.dispatchMu.Unlock()
	for _, fn := range queue {
		fn()
	}
}

// Dispatch 把函数投递到 UI 线程执行。
func (h *WebHost) Dispatch(fn func()) {
	if h == nil || fn == nil {
		return
	}
	h.dispatchMu.Lock()
	h.dispatchq = append(h.dispatchq, fn)
	h.dispatchMu.Unlock()
	_ = win32.PostThreadMessage(h.threadID, wmHostDispatch, 0, 0)
}

// Eval 在 UI 线程执行 JavaScript。
func (h *WebHost) Eval(script string) {
	if h == nil || h.chromium == nil {
		return
	}
	h.chromium.Eval(script)
}

// EvalAsync 从任意 goroutine 执行 JavaScript。
func (h *WebHost) EvalAsync(script string) {
	h.Dispatch(func() { h.Eval(script) })
}

// Emit 向页面投递 D-7 事件。
func (h *WebHost) Emit(event string, payload any) {
	message := map[string]any{
		"type":    "event",
		"event":   event,
		"payload": payload,
	}
	data, err := json.Marshal(message)
	if err != nil {
		return
	}
	h.EvalAsync("(function(){if(window.__TODO_HOST_DISPATCH__){window.__TODO_HOST_DISPATCH__(" + jsString(string(data)) + ");}})()")
}

// SendResponse 向页面回写 D-7 响应。
func (h *WebHost) SendResponse(id int64, ok bool, result any, code, message string) {
	response := map[string]any{
		"id": id,
		"ok": ok,
	}
	if ok {
		response["result"] = result
	} else {
		response["error"] = map[string]string{"code": code, "message": message}
	}
	data, err := json.Marshal(response)
	if err != nil {
		return
	}
	h.EvalAsync("(function(){if(window.__TODO_HOST_DISPATCH__){window.__TODO_HOST_DISPATCH__(" + jsString(string(data)) + ");}})()")
}

// Show 显示并置前主窗口。
func (h *WebHost) Show() {
	h.Dispatch(func() {
		if win32.IsIconic(h.hwnd) {
			win32.ShowWindow(h.hwnd, win32.SWRestore)
		} else {
			win32.ShowWindow(h.hwnd, win32.SWShow)
		}
		win32.SetForegroundWindow(h.hwnd)
		win32.UpdateWindow(h.hwnd)
		if h.chromium != nil {
			h.chromium.Focus()
		}
	})
}

// Hide 隐藏到托盘。
func (h *WebHost) Hide() {
	h.Dispatch(func() { win32.ShowWindow(h.hwnd, win32.SWHide) })
}

// Quit 销毁主窗口并结束消息循环。
func (h *WebHost) Quit() {
	if h == nil {
		return
	}
	h.quitting.Store(true)
	_ = win32.PostMessage(h.hwnd, win32.WMClose, 0, 0)
}

// SetHideOnClose 设置关闭窗口时隐藏还是退出。
func (h *WebHost) SetHideOnClose(value bool) {
	h.hideOnClose.Store(value)
}

// SetOnClose 设置关闭窗口时的提示回调（仅在隐藏模式下调用）。
func (h *WebHost) SetOnClose(fn func()) {
	h.onCloseMu.Lock()
	h.onClose = fn
	h.onCloseMu.Unlock()
}

// Handle 返回给 edge 的消息回调，实际转发给注册的 OnMessage。
func (h *WebHost) handleMessage(message string) {
	h.onMessageMu.Lock()
	handler := h.onMessage
	h.onMessageMu.Unlock()
	if handler != nil {
		handler(message)
	}
}

// SetMessageHandler 可在 Load 前替换消息处理器。
func (h *WebHost) SetMessageHandler(handler func(string)) {
	h.onMessageMu.Lock()
	h.onMessage = handler
	h.onMessageMu.Unlock()
}

// NativeHandle 返回窗口句柄。
func (h *WebHost) NativeHandle() windows.Handle {
	if h == nil {
		return 0
	}
	return h.hwnd
}

func mainWndProc(hwnd, message, wParam, lParam uintptr) uintptr {
	hostsMu.Lock()
	host := hosts[windows.Handle(hwnd)]
	hostsMu.Unlock()
	if host == nil {
		return win32.DefWindowProc(windows.Handle(hwnd), uint32(message), wParam, lParam)
	}

	switch uint32(message) {
	case win32.WMClose:
		if host.quitting.Load() {
			win32.DestroyWindow(windows.Handle(hwnd))
			return 0
		}
		if host.hideOnClose.Load() {
			win32.ShowWindow(windows.Handle(hwnd), win32.SWHide)
			host.onCloseMu.Lock()
			callback := host.onClose
			host.onCloseMu.Unlock()
			if callback != nil {
				callback()
			}
			return 0
		}
		win32.DestroyWindow(windows.Handle(hwnd))
		return 0

	case win32.WMDestroy:
		hostsMu.Lock()
		delete(hosts, windows.Handle(hwnd))
		hostsMu.Unlock()
		// 只有承载消息循环的主窗口销毁时才结束线程；捕获小窗共用同一线程。
		if host.running.Load() {
			win32.PostQuitMessage(0)
		}
		return 0

	case win32.WMSize:
		if host.chromium != nil {
			host.chromium.Resize()
		}
		return 0

	case win32.WMGetMinMaxInfo:
		info := (*win32.MinMaxInfo)(win32.PointerFromUintptr(lParam))
		info.PtMinTrackSize = win32.Point{X: minWidth, Y: minHeight}
		return 0

	case 0x0007: // WM_SETFOCUS
		if host.chromium != nil {
			host.chromium.Focus()
		}
		return 0
	}
	return win32.DefWindowProc(windows.Handle(hwnd), uint32(message), wParam, lParam)
}

func jsString(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
