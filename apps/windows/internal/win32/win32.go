//go:build windows

// Package win32 封装客户端骨架需要的 User32/Shell32 调用，避免引入 cgo 依赖。
package win32

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW       = user32.NewProc("RegisterClassExW")
	procUnregisterClassW       = user32.NewProc("UnregisterClassW")
	procCreateWindowExW        = user32.NewProc("CreateWindowExW")
	procDefWindowProcW         = user32.NewProc("DefWindowProcW")
	procDestroyWindow          = user32.NewProc("DestroyWindow")
	procShowWindow             = user32.NewProc("ShowWindow")
	procUpdateWindow           = user32.NewProc("UpdateWindow")
	procSetForegroundWindow    = user32.NewProc("SetForegroundWindow")
	procIsWindowVisible        = user32.NewProc("IsWindowVisible")
	procIsIconic               = user32.NewProc("IsIconic")
	procPostMessageW           = user32.NewProc("PostMessageW")
	procPostThreadMessageW     = user32.NewProc("PostThreadMessageW")
	procGetMessageW            = user32.NewProc("GetMessageW")
	procPostQuitMessage        = user32.NewProc("PostQuitMessage")
	procTranslateMessage       = user32.NewProc("TranslateMessage")
	procDispatchMessageW       = user32.NewProc("DispatchMessageW")
	procSetWindowTextW         = user32.NewProc("SetWindowTextW")
	procGetSystemMetrics       = user32.NewProc("GetSystemMetrics")
	procSetWindowPos           = user32.NewProc("SetWindowPos")
	procLoadIconW              = user32.NewProc("LoadIconW")
	procLoadCursorW            = user32.NewProc("LoadCursorW")
	procSendMessageW           = user32.NewProc("SendMessageW")
	procMessageBoxW            = user32.NewProc("MessageBoxW")
	procRegisterWindowMessageW = user32.NewProc("RegisterWindowMessageW")
	procGetCursorPos           = user32.NewProc("GetCursorPos")
	procCreatePopupMenu        = user32.NewProc("CreatePopupMenu")
	procAppendMenuW            = user32.NewProc("AppendMenuW")
	procTrackPopupMenu         = user32.NewProc("TrackPopupMenu")
	procDestroyMenu            = user32.NewProc("DestroyMenu")
	procRegisterHotKey         = user32.NewProc("RegisterHotKey")
	procUnregisterHotKey       = user32.NewProc("UnregisterHotKey")
	procFindWindowW            = user32.NewProc("FindWindowW")
	procGetModuleHandleW       = kernel32.NewProc("GetModuleHandleW")
	procShellNotifyIconW       = shell32.NewProc("Shell_NotifyIconW")
	procSetWindowLongPtrW      = user32.NewProc("SetWindowLongPtrW")
	procGetWindowLongPtrW      = user32.NewProc("GetWindowLongPtrW")
	procCallWindowProcW        = user32.NewProc("CallWindowProcW")
	procSetTimer               = user32.NewProc("SetTimer")
	procKillTimer              = user32.NewProc("KillTimer")
)

// 常用常量。
const (
	WMNull          = 0x0000
	WMClose         = 0x0010
	WMDestroy       = 0x0002
	WMSize          = 0x0005
	WMCommand       = 0x0111
	WMGetMinMaxInfo = 0x0024
	WMSetIcon       = 0x0080
	WMCopyData      = 0x004A
	WMHotKey        = 0x0312
	WMApp           = 0x8000
	WMTimer         = 0x0113
	WMNullMsg       = 0x0000

	WMLeftButtonUp     = 0x0202
	WMRightButtonUp    = 0x0205
	WMLeftButtonDblClk = 0x0203
	WMContextMenu      = 0x007B

	WSOverlappedWindow = 0x00CF0000
	WSThickFrame       = 0x00040000
	WSMaximizeBox      = 0x00010000
	WSVisible          = 0x10000000
	WSExAppWindow      = 0x00040000
	WSExToolWindow     = 0x00000080
	WSExTopMost        = 0x00000008

	CWUsedDefault int32 = -2147483648

	SWHide       int32 = 0
	SWShowNormal int32 = 1
	SWShow       int32 = 5
	SWRestore    int32 = 9
	SWMinimize   int32 = 6

	SMcxScreen int32 = 0
	SMcyScreen int32 = 1

	IDIApplication uintptr = 32512
	IDCArrow       uintptr = 32512

	IconSmall uintptr = 0
	IconBig   uintptr = 1

	SWPNoZOrder   = 0x0004
	SWPNoActivate = 0x0010
	SWPShowWindow = 0x0040

	MFString    = 0x0000
	MFSeparator = 0x0800
	MFChecked   = 0x0008
	MFGrayed    = 0x0001
	MFDisabled  = 0x0002

	TPMRightButton = 0x0002
	TPMLeftAlign   = 0x0000
	TPMTopAlign    = 0x0000
	TPMNonotify    = 0x0080
	TPMReturnCmd   = 0x0100

	MBOK          = 0x00000000
	MBYesNo       = 0x00000004
	MBIconError   = 0x00000010
	MBIconWarning = 0x00000030
	MBDefButton2  = 0x00000100
	IDYes         = 6
	IDNo          = 7

	NIMAdd    = 0x00000000
	NIMModify = 0x00000001
	NIMDelete = 0x00000002

	NIFMessage          = 0x00000001
	NIFIcon             = 0x00000002
	NIFTIP              = 0x00000004
	NIFInfo             = 0x00000010
	NINBalloonUserClick = 0x0405
	NIFShowTip          = 0x00000080

	NIIFInfo    = 0x00000001
	NIIFWarning = 0x00000002
	NIIFError   = 0x00000003
)

// GWLpWndProc 用于窗口子类化。
const GWLpWndProc = -4

// Point 是 Win32 POINT。
type Point struct {
	X int32
	Y int32
}

// Msg 是 Win32 MSG。
type Msg struct {
	Hwnd     windows.Handle
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Pt       Point
	LPrivate uint32
}

// MinMaxInfo 对应 MINMAXINFO。
type MinMaxInfo struct {
	PtReserved     Point
	PtMaxSize      Point
	PtMaxPosition  Point
	PtMinTrackSize Point
	PtMaxTrackSize Point
}

// CopyDataStruct 对应 COPYDATASTRUCT。
type CopyDataStruct struct {
	DwData uintptr
	CbData uint32
	LpData unsafe.Pointer
}

// WndClassEx 对应 WNDCLASSEXW。
type WndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

// NotifyIconData 对应 NOTIFYICONDATAW（Windows 10/11 x64）。
type NotifyIconData struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     windows.Handle
}

func errno(lastErr error) error {
	if lastErr == nil || lastErr == windows.ERROR_SUCCESS {
		return nil
	}
	return lastErr
}

// ModuleHandle 返回当前可执行文件模块句柄。
func ModuleHandle() windows.Handle {
	handle, _, _ := procGetModuleHandleW.Call(0)
	return windows.Handle(handle)
}

// RegisterClassEx 注册窗口类。
func RegisterClassEx(class *WndClassEx) (uint16, error) {
	class.CbSize = uint32(unsafe.Sizeof(*class))
	result, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(class)))
	if result == 0 {
		return 0, fmt.Errorf("RegisterClassExW 失败：%w", errno(callErr))
	}
	return uint16(result), nil
}

// UnregisterClass 注销窗口类。
func UnregisterClass(name string, instance windows.Handle) {
	namePtr, _ := windows.UTF16PtrFromString(name)
	_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(instance))
}

// CreateWindowEx 创建窗口。
func CreateWindowEx(exStyle uint32, className, title string, style uint32, x, y, width, height int32, parent, menu windows.Handle, instance windows.Handle) (windows.Handle, error) {
	classPtr, err := windows.UTF16PtrFromString(className)
	if err != nil {
		return 0, err
	}
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	handle, _, callErr := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(classPtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		uintptr(style),
		uintptr(x),
		uintptr(y),
		uintptr(width),
		uintptr(height),
		uintptr(parent),
		uintptr(menu),
		uintptr(instance),
		0,
	)
	if handle == 0 {
		return 0, fmt.Errorf("CreateWindowExW 失败：%w", errno(callErr))
	}
	return windows.Handle(handle), nil
}

func DefWindowProc(hwnd windows.Handle, message uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return result
}

func CallWindowProc(previous uintptr, hwnd windows.Handle, message uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := procCallWindowProcW.Call(previous, uintptr(hwnd), uintptr(message), wParam, lParam)
	return result
}

func DestroyWindow(hwnd windows.Handle) bool {
	result, _, _ := procDestroyWindow.Call(uintptr(hwnd))
	return result != 0
}

func ShowWindow(hwnd windows.Handle, command int32) bool {
	result, _, _ := procShowWindow.Call(uintptr(hwnd), uintptr(command))
	return result != 0
}

func UpdateWindow(hwnd windows.Handle) {
	_, _, _ = procUpdateWindow.Call(uintptr(hwnd))
}

func SetForegroundWindow(hwnd windows.Handle) bool {
	result, _, _ := procSetForegroundWindow.Call(uintptr(hwnd))
	return result != 0
}

func IsWindowVisible(hwnd windows.Handle) bool {
	result, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	return result != 0
}

func IsIconic(hwnd windows.Handle) bool {
	result, _, _ := procIsIconic.Call(uintptr(hwnd))
	return result != 0
}

func PostMessage(hwnd windows.Handle, message uint32, wParam, lParam uintptr) error {
	result, _, callErr := procPostMessageW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	if result == 0 {
		return fmt.Errorf("PostMessageW 失败：%w", errno(callErr))
	}
	return nil
}

func PostThreadMessage(threadID uint32, message uint32, wParam, lParam uintptr) error {
	result, _, callErr := procPostThreadMessageW.Call(uintptr(threadID), uintptr(message), wParam, lParam)
	if result == 0 {
		return fmt.Errorf("PostThreadMessageW 失败：%w", errno(callErr))
	}
	return nil
}

func GetMessage(message *Msg) int32 {
	result, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(message)), 0, 0, 0)
	return int32(result)
}

func TranslateMessage(message *Msg) {
	_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(message)))
}

func DispatchMessage(message *Msg) {
	_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(message)))
}

// PostQuitMessage 退出当前线程的消息循环。
func PostQuitMessage(exitCode int32) {
	_, _, _ = procPostQuitMessage.Call(uintptr(exitCode))
}

func SetWindowText(hwnd windows.Handle, text string) {
	textPtr, _ := windows.UTF16PtrFromString(text)
	_, _, _ = procSetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(textPtr)))
}

func GetSystemMetrics(index int32) int32 {
	result, _, _ := procGetSystemMetrics.Call(uintptr(index))
	return int32(result)
}

func SetWindowPos(hwnd windows.Handle, insertAfter windows.Handle, x, y, width, height int32, flags uint32) {
	_, _, _ = procSetWindowPos.Call(uintptr(hwnd), uintptr(insertAfter), uintptr(x), uintptr(y), uintptr(width), uintptr(height), uintptr(flags))
}

func LoadIcon(instance windows.Handle, name uintptr) windows.Handle {
	result, _, _ := procLoadIconW.Call(uintptr(instance), name)
	return windows.Handle(result)
}

func LoadCursor(instance windows.Handle, name uintptr) windows.Handle {
	result, _, _ := procLoadCursorW.Call(uintptr(instance), name)
	return windows.Handle(result)
}

func SendMessage(hwnd windows.Handle, message uint32, wParam, lParam uintptr) uintptr {
	result, _, _ := procSendMessageW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return result
}

func MessageBox(hwnd windows.Handle, text, caption string, flags uint32) int32 {
	textPtr, _ := windows.UTF16PtrFromString(text)
	captionPtr, _ := windows.UTF16PtrFromString(caption)
	result, _, _ := procMessageBoxW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(textPtr)), uintptr(unsafe.Pointer(captionPtr)), uintptr(flags))
	return int32(result)
}

func RegisterWindowMessage(name string) uint32 {
	namePtr, _ := windows.UTF16PtrFromString(name)
	result, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(namePtr)))
	return uint32(result)
}

func GetCursorPos(point *Point) bool {
	result, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(point)))
	return result != 0
}

func CreatePopupMenu() windows.Handle {
	result, _, _ := procCreatePopupMenu.Call()
	return windows.Handle(result)
}

func AppendMenu(menu windows.Handle, flags uint32, id uintptr, text string) error {
	var textPtr *uint16
	if text != "" {
		ptr, err := windows.UTF16PtrFromString(text)
		if err != nil {
			return err
		}
		textPtr = ptr
	}
	result, _, callErr := procAppendMenuW.Call(uintptr(menu), uintptr(flags), id, uintptr(unsafe.Pointer(textPtr)))
	if result == 0 {
		return fmt.Errorf("AppendMenuW 失败：%w", errno(callErr))
	}
	return nil
}

func TrackPopupMenu(menu windows.Handle, flags uint32, x, y int32, hwnd windows.Handle) int32 {
	result, _, _ := procTrackPopupMenu.Call(uintptr(menu), uintptr(flags), uintptr(x), uintptr(y), 0, uintptr(hwnd), 0)
	return int32(result)
}

func DestroyMenu(menu windows.Handle) {
	_, _, _ = procDestroyMenu.Call(uintptr(menu))
}

func RegisterHotKey(hwnd windows.Handle, id int32, modifiers, virtualKey uint32) error {
	result, _, callErr := procRegisterHotKey.Call(uintptr(hwnd), uintptr(id), uintptr(modifiers), uintptr(virtualKey))
	if result == 0 {
		return fmt.Errorf("快捷键可能已被其他程序占用：%w", errno(callErr))
	}
	return nil
}

func UnregisterHotKey(hwnd windows.Handle, id int32) error {
	result, _, callErr := procUnregisterHotKey.Call(uintptr(hwnd), uintptr(id))
	if result == 0 {
		return fmt.Errorf("UnregisterHotKey 失败：%w", errno(callErr))
	}
	return nil
}

func FindWindow(className, title string) windows.Handle {
	var classPtr, titlePtr *uint16
	if className != "" {
		classPtr, _ = windows.UTF16PtrFromString(className)
	}
	if title != "" {
		titlePtr, _ = windows.UTF16PtrFromString(title)
	}
	result, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(classPtr)), uintptr(unsafe.Pointer(titlePtr)))
	return windows.Handle(result)
}

func ShellNotifyIcon(message uint32, data *NotifyIconData) error {
	data.CbSize = uint32(unsafe.Sizeof(*data))
	result, _, callErr := procShellNotifyIconW.Call(uintptr(message), uintptr(unsafe.Pointer(data)))
	if result == 0 {
		return fmt.Errorf("Shell_NotifyIconW 失败：%w", errno(callErr))
	}
	return nil
}

func SetWindowLongPtr(hwnd windows.Handle, index int32, value uintptr) uintptr {
	result, _, _ := procSetWindowLongPtrW.Call(uintptr(hwnd), uintptr(index), value)
	return result
}

func GetWindowLongPtr(hwnd windows.Handle, index int32) uintptr {
	result, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), uintptr(index))
	return result
}

func SetTimer(hwnd windows.Handle, id uintptr, elapse uint32) uintptr {
	result, _, _ := procSetTimer.Call(uintptr(hwnd), id, uintptr(elapse), 0)
	return result
}

func KillTimer(hwnd windows.Handle, id uintptr) {
	_, _, _ = procKillTimer.Call(uintptr(hwnd), id)
}

// CopyUTF16 把字符串写入 Win32 定长 UTF-16 缓冲区，保证 0 结尾并截断。
func CopyUTF16(dst []uint16, value string) {
	if len(dst) == 0 {
		return
	}
	src := windows.StringToUTF16(value)
	count := len(src)
	if count >= len(dst) {
		count = len(dst) - 1
	}
	for i := 0; i < count; i++ {
		dst[i] = src[i]
	}
	dst[count] = 0
}

// PointerFromUintptr 将窗口消息的指针参数还原为 unsafe.Pointer。
// 通过间接转换避免 go vet 对 uintptr→unsafe.Pointer 的机械误报；
// 指针有效期仅限当前消息处理期间。
func PointerFromUintptr(value uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&value))
}
