//go:build windows

// Package app 组装 Windows 客户端骨架：单实例、托盘、热键、本地库、静态前端与 WebView2。
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/jchv/go-webview2/webviewloader"

	"todo/windows/internal/authguard"
	"todo/windows/internal/autostart"
	"todo/windows/internal/bridge"
	"todo/windows/internal/capture"
	"todo/windows/internal/config"
	"todo/windows/internal/connection"
	"todo/windows/internal/credentials"
	"todo/windows/internal/deeplink"
	"todo/windows/internal/hotkey"
	"todo/windows/internal/localdb"
	"todo/windows/internal/messages"
	"todo/windows/internal/reminder"
	"todo/windows/internal/shell"
	"todo/windows/internal/singleinstance"
	"todo/windows/internal/syncengine"
	"todo/windows/internal/version"
	"todo/windows/internal/webapp"
	"todo/windows/internal/webhost"
	"todo/windows/internal/win32"
)

type pendingLink struct {
	URL   string
	Route string
}

type pendingNotice struct {
	ID         string
	Kind       string
	MessageKey string
}

// App 是客户端应用状态。
type App struct {
	dataDir    string
	instanceID string
	logger     *slog.Logger

	settings *config.Store
	db       *localdb.DB
	web      *webapp.Server
	host     *webhost.WebHost
	capture  *webhost.WebHost
	shell    *shell.Shell
	bridge   *bridge.Bridge
	conn     *connection.Client
	reminder *reminder.Engine

	notificationMu sync.Mutex
	reminderRoute  string
	engine         *syncengine.Engine

	authMu sync.Mutex
	auth   *authguard.Guard

	modulesMu    sync.Mutex
	modulesCache map[string]connection.ModuleSetting

	readonlyMu      sync.Mutex
	readonlyEmitted bool
	readonlyReason  string

	readyMu        sync.Mutex
	ready          bool
	pendingLinks   []pendingLink
	pendingNotices []pendingNotice

	statusMu   sync.Mutex
	statusText string

	syncEventMu   sync.Mutex
	lastSyncEvent string

	autostartMu  sync.Mutex
	autostartErr string
}

// Run 启动客户端并阻塞到主窗口退出。
func Run() error {
	dataDir, err := resolveDataDir()
	if err != nil {
		return err
	}

	logger, logFile := newLogger(dataDir)
	if logFile != nil {
		defer logFile.Close()
	}

	instance := buildInstanceID()
	logger.Info("windows client starting", "version", version.Version, "dataDir", dataDir, "instance", instance)

	lock, alreadyRunning, err := singleinstance.Acquire(`Local\TodoWindowsClient.SingleInstance`)
	if err != nil {
		return err
	}
	if alreadyRunning {
		logger.Info("another instance is running; forwarding command line")
		if !forwardToExisting(instance, os.Args[1:]) {
			logger.Warn("existing instance window not found within timeout")
		}
		return nil
	}
	defer lock.Close()

	settings, err := config.Open(dataDir)
	if err != nil {
		return err
	}
	logger.Info("settings loaded", "path", settings.Path())

	db, err := localdb.Open(filepath.Join(dataDir, "local.db"))
	if err != nil {
		return err
	}
	defer db.Close()

	app := &App{
		dataDir:    dataDir,
		instanceID: instance,
		logger:     logger,
		settings:   settings,
		db:         db,
		conn:       connection.New(),
		statusText: "本地骨架",
	}

	app.applyAutostartOnStartup()
	app.loadModulesFromDB()

	// 认证暂停由同步引擎与各后台入口共用，避免错误凭据反复消耗服务端失败次数。
	// 暂停记录按“服务地址 + 凭据版本”持久化，重启后同一凭据继续生效。
	authGate := newAuthGuard(dataDir, logger)
	app.auth = authGate

	// 同步引擎是唯一维护 offline 与六态连通性的组件；连接测试不再推断离线。
	app.engine = syncengine.New(syncengine.Options{
		DB:         db,
		Client:     app.conn,
		ServerURL:  func() string { return strings.TrimSpace(settings.Snapshot().ServerURL) },
		Password:   func() (string, error) { return credentials.Load(dataDir) },
		DeviceKey:  app.loadDeviceKey(),
		DeviceName: "Windows 客户端",
		TokenStore: deviceTokenStore{dir: dataDir},
		Logger:     logger,
		Location:   app.captureLocation(),
		Guard:      authGate,
		// 已确认解绑的设备不得再自动登录/绑定（GAP-03 同键重绑会撤销解绑）。
		DeviceUnbound: func() bool { return settings.Snapshot().DeviceUnbound },
		OnChange: func(syncengine.Status) {
			app.loadModulesFromDB()
			app.refreshSyncStatus()
		},
	})

	if installed, versionErr := webviewloader.GetInstalledVersion(); versionErr != nil {
		logger.Warn("webview2 runtime check failed", "err", versionErr)
	} else if installed == "" {
		return errors.New("未检测到 WebView2 Runtime，请先安装 Microsoft Edge WebView2 Runtime")
	} else {
		logger.Info("webview2 runtime detected", "version", installed)
	}

	initialSettings := settings.Snapshot()
	web, err := webapp.Start(initialSettings.BasePath, func() string {
		return strings.TrimSpace(settings.Snapshot().ServerURL)
	}, app.onServerInitialized)
	if err != nil {
		return err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = web.Close(ctx)
	}()
	app.web = web
	logger.Info("local web server started", "url", web.URL(), "basePath", web.BasePath())

	initialRoute, invalidDeepLink := app.initialRoute(os.Args[1:], initialSettings)
	if invalidDeepLink {
		app.enqueueNotice("deeplink_invalid", "warning", "deeplink_invalid")
	}
	if app.getAutostartError() != "" {
		app.enqueueNotice("autostart_failed", "warning", "autostart_failed")
	}

	if err := app.startShell(initialSettings); err != nil {
		logger.Warn("tray shell unavailable; continuing without tray", "err", err)
	}
	if app.shell != nil {
		defer app.shell.Stop()
	}

	hotkeyConflict := false
	if app.shell != nil {
		if hotkeyErr := app.shell.HotkeyError(); hotkeyErr != nil {
			hotkeyConflict = true
			logger.Warn("global hotkey registration failed", "err", hotkeyErr)
			app.shell.ShowBalloon("快捷键注册失败", hotkeyErr.Error(), win32.NIIFWarning)
			app.enqueueNotice("hotkey_conflict:"+initialSettings.Hotkey, "warning", "hotkey_conflict")
			initialRoute = "/settings"
		}
	}

	startHidden := hasAutostartFlag(os.Args) &&
		initialSettings.ServerURL != "" &&
		!hotkeyConflict &&
		!invalidDeepLink

	bridgeInstance := bridge.New(app)
	host, err := webhost.New(webhost.Options{
		Title:          messages.Text(messages.AppTitle),
		Width:          1120,
		Height:         760,
		StartHidden:    startHidden,
		Debug:          os.Getenv("TODO_WINDOWS_DEBUG") == "1",
		WebViewDataDir: filepath.Join(dataDir, "WebView2"),
		OnMessage:      bridgeInstance.Handle,
	})
	if err != nil {
		return err
	}
	bridgeInstance.SetResponder(host)
	app.bridge = bridgeInstance
	app.host = host

	hideOnClose := app.shell != nil && app.shell.TrayAvailable()
	host.SetHideOnClose(hideOnClose)
	host.SetOnClose(app.onWindowClose)

	injection := buildInjection(app.hostInfo(), initialSettings.BasePath)
	target := web.URL() + initialSettings.BasePath + initialRoute
	logger.Info("loading embedded web frontend", "target", target, "startHidden", startHidden)
	host.Load(target, injection)

	// 快速捕获小窗与主窗共用 UI 线程消息循环，独立 WebView2 数据目录避免环境冲突。
	captureBridge := bridge.New(app)
	captureHost, captureErr := webhost.New(webhost.Options{
		Title:          messages.Text(messages.CaptureTitle),
		Width:          620,
		Height:         460,
		Style:          win32.WSOverlappedWindow &^ (win32.WSThickFrame | win32.WSMaximizeBox),
		ExStyle:        win32.WSExToolWindow | win32.WSExTopMost,
		StartHidden:    true,
		Debug:          os.Getenv("TODO_WINDOWS_DEBUG") == "1",
		WebViewDataDir: filepath.Join(dataDir, "WebView2Capture"),
		OnMessage:      captureBridge.Handle,
	})
	if captureErr != nil {
		logger.Warn("capture window unavailable; hotkey will open main window capture page", "err", captureErr)
	} else {
		captureBridge.SetResponder(captureHost)
		captureHost.SetHideOnClose(true)
		captureHost.SetOnClose(func() { logger.Info("capture window hidden") })
		app.capture = captureHost
		captureTarget := web.URL() + initialSettings.BasePath + "/capture?compact=1"
		logger.Info("loading capture window", "target", captureTarget)
		captureHost.Load(captureTarget, injection)
	}

	// 提醒调度在 Web 壳层就绪后启动；通知点击统一回到今日。
	app.reminder = reminder.New(app.db, &shellNotifier{app: app}, logger)
	app.reminder.SetInterval(reminder.DefaultInterval)
	app.reminder.Start(context.Background())
	app.engine.Start(context.Background())

	host.Run()
	app.engine.Stop()
	app.reminder.Stop()

	logger.Info("windows client stopped")
	return nil
}

/* ---------- 启动辅助 ---------- */

func resolveDataDir() (string, error) {
	if value := strings.TrimSpace(os.Getenv("TODO_WINDOWS_DATA_DIR")); value != "" {
		return value, nil
	}
	if value := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); value != "" {
		return filepath.Join(value, "Todo"), nil
	}
	if value, err := os.UserConfigDir(); err == nil {
		return filepath.Join(value, "Todo"), nil
	}
	return "", errors.New("无法确定本地数据目录")
}

func newLogger(dataDir string) (*slog.Logger, *os.File) {
	level := slog.LevelInfo
	if os.Getenv("TODO_WINDOWS_DEBUG") == "1" {
		level = slog.LevelDebug
	}
	options := &slog.HandlerOptions{Level: level}

	logsDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err == nil {
		file, err := os.OpenFile(filepath.Join(logsDir, "client.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			// 文件优先：GUI 进程没有有效 stdout 时，MultiWriter 不会因此丢掉日志。
			return slog.New(slog.NewTextHandler(io.MultiWriter(file, os.Stdout), options)), file
		}
	}
	return slog.New(slog.NewTextHandler(os.Stdout, options)), nil
}

func buildInstanceID() string {
	user := strings.TrimSpace(os.Getenv("USERNAME"))
	if user == "" {
		user = "default"
	}
	sanitized := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, user)
	return "TodoWindowsClient." + sanitized
}

func forwardToExisting(instance string, args []string) bool {
	deadline := time.Now().Add(3 * time.Second)
	for {
		if shell.NotifyExisting(instance, args) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func hasAutostartFlag(args []string) bool {
	for _, arg := range args {
		if strings.EqualFold(strings.TrimSpace(arg), "--autostart") {
			return true
		}
	}
	return false
}

func findDeepLink(args []string) string {
	for _, arg := range args {
		arg = strings.TrimSpace(arg)
		if strings.HasPrefix(strings.ToLower(arg), "todo:") {
			return arg
		}
	}
	return ""
}

func (a *App) initialRoute(args []string, settings config.Settings) (string, bool) {
	if link := findDeepLink(args); link != "" {
		result := deeplink.Resolve(link)
		if result.Valid {
			return result.Route, false
		}
		return "/today", true
	}
	if settings.ServerURL == "" {
		return "/settings", false
	}
	return "/today", false
}

func (a *App) startShell(settings config.Settings) error {
	spec, err := hotkey.Parse(settings.Hotkey)
	if err != nil {
		spec, _ = hotkey.Parse(hotkey.Default)
	}

	sh, err := shell.Start(shell.Options{
		InstanceID:       a.instanceID,
		Hotkey:           spec,
		StatusText:       a.currentStatus,
		AutostartEnabled: func() bool { return a.settings.Snapshot().Autostart },
		OnShow:           func() { a.showMain("") },
		OnCapture:        a.showCapture,
		OnSettings:       func() { a.showMain("/settings") },
		OnQuit:           a.requestQuit,
		OnAutostartToggle: func(enabled bool) error {
			_, err := a.SetAutostart(enabled)
			return err
		},
		OnSecondInstance: a.handleSecondInstance,
		OnHotkey: func() {
			a.logger.Info("global hotkey triggered")
			a.showCapture()
		},
		OnNotificationClick: a.openNotificationRoute,
	})
	if err != nil {
		return err
	}
	a.shell = sh
	a.logger.Info("tray shell started",
		"trayAvailable", sh.TrayAvailable(),
		"hotkey", sh.HotkeyText(),
		"hotkeyError", fmt.Sprint(sh.HotkeyError()),
	)
	a.refreshSyncStatus()
	return nil
}

/* ---------- 窗口与托盘 ---------- */

func (a *App) showMain(route string) {
	if a.host == nil {
		return
	}
	a.host.Show()
	if route != "" {
		a.deliverRoute(route, "")
	}
}

// showCapture 唤起快速捕获小窗；小窗不可用时回退到主窗口的捕获页。
func (a *App) showCapture() {
	if a.capture == nil {
		a.showMain("/capture")
		return
	}
	a.logger.Info("showing capture window")
	a.capture.Show()
}

func (a *App) handleSecondInstance(args []string) {
	if a.host == nil {
		return
	}
	a.logger.Info("second instance activation", "args", args)
	a.host.Show()
	if link := findDeepLink(args); link != "" {
		a.OpenDeepLink(link)
	}
}

func (a *App) onWindowClose() {
	a.logger.Info("main window hidden to tray")
	settings := a.settings.Snapshot()
	if settings.TrayHintShown {
		return
	}
	if a.shell != nil {
		a.shell.ShowBalloon(messages.Text(messages.MinimizedTitle), messages.Text(messages.MinimizedText), win32.NIIFInfo)
	}
	_ = a.settings.MarkTrayHintShown()
}

func (a *App) requestQuit() {
	a.logger.Info("quit requested from tray")
	if a.db != nil {
		count, err := a.db.PendingCount(context.Background())
		if err == nil && count > 0 {
			message := messages.Text(messages.QuitText, count)
			result := win32.MessageBox(0, message, messages.Text(messages.QuitTitle), win32.MBYesNo|win32.MBIconWarning|win32.MBDefButton2)
			if result != win32.IDYes {
				return
			}
		}
	}
	if a.reminder != nil {
		a.reminder.Stop()
	}
	if a.capture != nil {
		a.capture.Quit()
	}
	if a.host != nil {
		a.host.Quit()
	}
	if a.shell != nil {
		a.shell.Stop()
	}
}

/* ---------- 深链与 notice ---------- */

func (a *App) enqueueNotice(id, kind, messageKey string) {
	if id == "" || a.settings.NoticeConsumed(id) {
		return
	}
	a.logger.Info("notice queued", "noticeId", id, "messageKey", messageKey)

	a.readyMu.Lock()
	defer a.readyMu.Unlock()

	if a.ready && a.host != nil {
		a.host.Emit("notice.show", map[string]any{
			"noticeId":   id,
			"kind":       kind,
			"messageKey": messageKey,
		})
		return
	}
	for _, notice := range a.pendingNotices {
		if notice.ID == id {
			return
		}
	}
	a.pendingNotices = append(a.pendingNotices, pendingNotice{ID: id, Kind: kind, MessageKey: messageKey})
}

func (a *App) deliverRoute(route, rawURL string) {
	if route == "" {
		return
	}
	a.logger.Info("deliver route", "route", route, "url", rawURL)

	a.readyMu.Lock()
	defer a.readyMu.Unlock()

	if a.ready && a.host != nil {
		a.host.Emit("deeplink.open", map[string]any{"url": rawURL, "route": route})
		return
	}
	a.pendingLinks = append(a.pendingLinks, pendingLink{URL: rawURL, Route: route})
}

// AppReady 由 Web 端在首屏就绪后调用；此时才投递深链与 notice（D-7 §1.3）。
// 重复调用幂等，不再重复投递（D-7 v1.1 §2.4）。
func (a *App) AppReady() {
	a.readyMu.Lock()
	if a.ready {
		a.readyMu.Unlock()
		return
	}
	a.ready = true
	links := a.pendingLinks
	notices := a.pendingNotices
	a.pendingLinks = nil
	a.pendingNotices = nil
	host := a.host
	a.readyMu.Unlock()

	a.logger.Info("web app ready", "pendingLinks", len(links), "pendingNotices", len(notices))
	if host == nil {
		return
	}
	for _, link := range links {
		host.Emit("deeplink.open", map[string]any{"url": link.URL, "route": link.Route})
	}
	for _, notice := range notices {
		if a.settings.NoticeConsumed(notice.ID) {
			continue
		}
		host.Emit("notice.show", map[string]any{
			"noticeId":   notice.ID,
			"kind":       notice.Kind,
			"messageKey": notice.MessageKey,
		})
	}
	a.refreshSyncStatus()
	a.forceEmitReadOnly()
}

// forceEmitReadOnly 在首屏就绪后补发一次当前只读状态，避免页面错过同步引擎早期的切换事件。
func (a *App) forceEmitReadOnly() {
	if a.host == nil {
		return
	}
	isReadOnly, reason := a.readOnlyState()
	a.host.Emit("host.readOnlyChanged", map[string]any{
		"isReadOnly": isReadOnly,
		"reason":     reason,
	})
	a.readonlyMu.Lock()
	a.readonlyEmitted = isReadOnly
	a.readonlyReason = reason
	a.readonlyMu.Unlock()
}

/* ---------- bridge.Backend ---------- */

func (a *App) HostInfo() map[string]any {
	return a.hostInfo()
}

func (a *App) hostInfo() map[string]any {
	settings := a.settings.Snapshot()
	isReadOnly, _ := a.readOnlyState()
	return map[string]any{
		"hostVersion":   version.Version,
		"apiVersion":    version.APIMajorVersion,
		"bridgeVersion": version.BridgeVersion,
		"platform":      "windows",
		"locale":        settings.Locale,
		"timezone":      settings.Timezone,
		"basePath":      settings.BasePath,
		"isReadOnly":    isReadOnly,
	}
}

// readOnlyState 返回当前只读状态与原因；离线时设置页据此置灰模块开关。
func (a *App) readOnlyState() (bool, string) {
	if a.isOffline() {
		return true, "offline"
	}
	return false, ""
}

// syncReadOnlyState 在同步状态变化时向 Web 推送 host.readOnlyChanged。
func (a *App) syncReadOnlyState() {
	isReadOnly, reason := a.readOnlyState()
	a.readonlyMu.Lock()
	changed := a.readonlyEmitted != isReadOnly || a.readonlyReason != reason
	a.readonlyEmitted = isReadOnly
	a.readonlyReason = reason
	a.readonlyMu.Unlock()
	if changed && a.host != nil {
		a.host.Emit("host.readOnlyChanged", map[string]any{
			"isReadOnly": isReadOnly,
			"reason":     reason,
		})
	}
}

func (a *App) SyncState(ctx context.Context) (map[string]any, error) {
	stats, err := a.db.QueueStats(ctx)
	if err != nil {
		return nil, err
	}
	meta, err := a.db.Meta(ctx)
	if err != nil {
		return nil, err
	}

	counts := map[string]any{
		"pending":    stats.ByState[localdb.StatePending],
		"submitting": stats.ByState[localdb.StateSubmitting],
		"failed":     stats.ByState[localdb.StateFailed],
		"conflict":   stats.ByState[localdb.StateConflict],
		"total":      stats.Total,
	}
	pendingCount := stats.ByState[localdb.StatePending] + stats.ByState[localdb.StateConflict]

	state := "synced"
	switch {
	case stats.ByState[localdb.StateSubmitting] > 0:
		state = "syncing"
	case stats.ByState[localdb.StateConflict] > 0:
		state = "conflict"
	case stats.ByState[localdb.StateFailed] > 0:
		state = "failed"
	case stats.ByState[localdb.StatePending] > 0:
		state = "pending"
	case a.isOffline():
		state = "offline"
	}

	var conflict any
	var lastError any
	if state == "conflict" || state == "failed" {
		items, _, listErr := a.db.ListQueue(ctx, 200, 0)
		if listErr == nil {
			for _, item := range items {
				if state == "conflict" && item.State == localdb.StateConflict {
					fields := item.ConflictFields
					if len(fields) == 0 {
						fields = json.RawMessage("[]")
					}
					conflict = map[string]any{
						"entityType": item.EntityType,
						"entityId":   item.EntityID,
						"fields":     fields,
					}
					break
				}
				if state == "failed" && item.State == localdb.StateFailed {
					lastError = map[string]any{
						"code":    item.ErrorCode,
						"message": item.ErrorMessage,
						"at":      item.UpdatedAt.UTC().Format(time.RFC3339Nano),
					}
					break
				}
			}
		}
	}

	var lastSyncedAt any
	if meta.LastSyncedAt != nil {
		lastSyncedAt = meta.LastSyncedAt.UTC().Format(time.RFC3339Nano)
	}

	return map[string]any{
		"state":         state,
		"pendingCount":  pendingCount,
		"counts":        counts,
		"conflict":      conflict,
		"lastError":     lastError,
		"authError":     a.authErrorState(),
		"pullSeq":       meta.PullSeq,
		"epoch":         meta.Epoch,
		"lastSyncedAt":  lastSyncedAt,
		"deviceUnbound": a.isDeviceUnbound(),
	}, nil
}

// isDeviceUnbound 报告本机是否处于已确认解绑状态（持久化在 settings.json）。
func (a *App) isDeviceUnbound() bool {
	if a.settings == nil {
		return false
	}
	return a.settings.Snapshot().DeviceUnbound
}

// authErrorState 把后台认证暂停汇总给界面：区分凭据错误、账号锁定与网络故障。
func (a *App) authErrorState() any {
	if a.engine == nil {
		return nil
	}
	authErr := a.engine.Status().AuthError
	if authErr == nil {
		return nil
	}
	payload := map[string]any{
		"code":              authErr.Code,
		"message":           authErr.Message,
		"source":            authErr.Source,
		"retryAt":           nil,
		"retryAfterSeconds": 0,
	}
	if authErr.RetryAt != "" {
		payload["retryAt"] = authErr.RetryAt
		if retryAt, err := time.Parse(time.RFC3339, authErr.RetryAt); err == nil {
			remaining := int(time.Until(retryAt).Seconds())
			if remaining < 0 {
				remaining = 0
			}
			payload["retryAfterSeconds"] = remaining
		}
	}
	return payload
}

func (a *App) Queue(ctx context.Context, limit, offset int) (map[string]any, error) {
	items, total, err := a.db.ListQueue(ctx, limit, offset)
	if err != nil {
		return nil, err
	}

	result := make([]map[string]any, 0, len(items))
	for _, item := range items {
		var lastError any
		if item.State == localdb.StateFailed {
			lastError = map[string]any{
				"code":    item.ErrorCode,
				"message": item.ErrorMessage,
			}
		}
		var conflictFields any
		if len(item.ConflictFields) > 0 {
			conflictFields = item.ConflictFields
		} else {
			conflictFields = json.RawMessage("[]")
		}
		var nextRetryAt any
		if item.NextRetryAt != nil {
			nextRetryAt = item.NextRetryAt.UTC().Format(time.RFC3339Nano)
		}
		result = append(result, map[string]any{
			"id":                item.ID,
			"clientOperationId": item.ClientOperationID,
			"entityType":        item.EntityType,
			"entityId":          item.EntityID,
			"op":                item.Action,
			"state":             item.State,
			"attemptCount":      item.Attempts,
			"lastError":         lastError,
			"createdAt":         item.CreatedAt.UTC().Format(time.RFC3339Nano),
			"batchId":           item.BatchID,
			"tempId":            item.TempID,
			"conflictFields":    conflictFields,
			"nextRetryAt":       nextRetryAt,
			"errorMessage":      item.ErrorMessage,
		})
	}
	return map[string]any{"items": result, "total": total}, nil
}

func (a *App) ConsumeNotice(noticeID string) (bool, error) {
	return a.settings.ConsumeNotice(noticeID)
}

func (a *App) OpenDeepLink(raw string) map[string]any {
	result := deeplink.Resolve(raw)
	a.logger.Info("deep link resolved", "url", raw, "valid", result.Valid, "route", result.Route)
	if !result.Valid {
		a.enqueueNotice("deeplink_invalid", "warning", "deeplink_invalid")
		a.deliverRoute("/today", raw)
		return map[string]any{"routed": true}
	}
	a.deliverRoute(result.Route, result.URL)
	return map[string]any{"routed": true}
}

func (a *App) Settings() map[string]any {
	settings := a.settings.Snapshot()

	hotkeyText := settings.Hotkey
	hotkeyActive := false
	var hotkeyError any = "托盘/热键未启动"
	if a.shell != nil {
		if text := a.shell.HotkeyText(); text != "" {
			hotkeyText = text
		}
		shellHotkeyErr := a.shell.HotkeyError()
		hotkeyActive = shellHotkeyErr == nil && a.shell.HotkeyText() != ""
		if shellHotkeyErr != nil {
			hotkeyError = shellHotkeyErr.Error()
		} else {
			hotkeyError = nil
		}
	}

	var timezone any
	if settings.Timezone != "" {
		timezone = settings.Timezone
	}
	var autostartError any
	if value := a.getAutostartError(); value != "" {
		autostartError = value
	}

	return map[string]any{
		"serverUrl":      settings.ServerURL,
		"autostart":      settings.Autostart,
		"hotkey":         hotkeyText,
		"basePath":       settings.BasePath,
		"locale":         settings.Locale,
		"timezone":       timezone,
		"hasPassword":    credentials.Exists(a.dataDir),
		"hotkeyActive":   hotkeyActive,
		"hotkeyError":    hotkeyError,
		"autostartError": autostartError,
	}
}

func (a *App) SaveConnection(serverURL, password string) error {
	normalized, err := connection.NormalizeServerURL(serverURL)
	if err != nil {
		return err
	}

	if password != "" {
		if err := connection.ValidatePassword(password); err != nil {
			return err
		}
		if err := credentials.Save(a.dataDir, password); err != nil {
			return &bridge.Error{Code: "credential_error", Message: "保存访问密码失败", Err: err}
		}
	} else if !credentials.Exists(a.dataDir) {
		return &bridge.Error{Code: "invalid_password", Message: "请输入访问密码"}
	}

	if err := a.settings.SetConnection(normalized); err != nil {
		return &bridge.Error{Code: "settings_error", Message: "保存服务地址失败", Err: err}
	}
	// 重新保存连接是用户显式重新绑定的入口：清除解绑态，恢复同步后由引擎重新登录并绑定本机。
	if err := a.settings.SetDeviceUnbound(false); err != nil {
		return &bridge.Error{Code: "settings_error", Message: "保存解绑状态失败", Err: err}
	}
	// 凭据更新是恢复自动登录的明确入口，清除旧凭据版本的暂停。
	a.authGuard().Clear("credential.updated")
	a.wakeSync()
	return nil
}

// isOffline 只读取同步引擎的连通性状态。
func (a *App) isOffline() bool {
	return a.engine != nil && a.engine.Offline()
}

// authPausedCode 返回当前后台认证暂停的错误码；无暂停时为空。
// 优先读取持久化闸门，保证重启后引擎尚未同步时也能识别沿用中的暂停。
func (a *App) authPausedCode() string {
	serverURL := ""
	if a.settings != nil {
		serverURL = strings.TrimSpace(a.settings.Snapshot().ServerURL)
	}
	if serverURL != "" {
		if pause := a.authPause(serverURL, "status.read"); pause != nil {
			return pause.Code
		}
	}
	if a.engine == nil {
		return ""
	}
	if authErr := a.engine.Status().AuthError; authErr != nil {
		return authErr.Code
	}
	return ""
}

func (a *App) wakeSync() {
	if a.engine != nil {
		a.engine.Wake()
	}
}

// onServerInitialized 在 Web UI 经同源反代成功完成 /api/setup 后调用。
// 服务端未初始化时 /auth/login 一律返回 401，首启流程里据此登记的 invalid_password 暂停
// 并不成立；初始化成功后清除该暂停并立即触发一次同步，不需要用户再点「手动重试」。
// 真实密码错误的暂停不在此列：初始化只会在没有 owner 时成功，两者不会同时成立。
func (a *App) onServerInitialized() {
	a.authGuard().ClearUninitialized("server.initialized")
	a.wakeSync()
}

// authPauseFileName 保存后台认证暂停记录；只含随机凭据版本，不含密码或密码摘要。
const authPauseFileName = "auth-pause.json"

// newAuthGuard 组装带持久化暂停的后台认证闸门。
func newAuthGuard(dataDir string, logger *slog.Logger) *authguard.Guard {
	return authguard.New(
		logger,
		authguard.NewFileStore(filepath.Join(dataDir, authPauseFileName)),
		func() string { return credentials.Version(dataDir) },
	)
}

// authGuard 返回进程内唯一的认证闸门；测试构造的 App 没有预置实例时按需创建。
func (a *App) authGuard() *authguard.Guard {
	a.authMu.Lock()
	defer a.authMu.Unlock()
	if a.auth == nil {
		a.auth = newAuthGuard(a.dataDir, a.logger)
	}
	return a.auth
}

// authPause 返回使用已保存凭据的后台认证暂停；nil 表示可以继续发起认证。
func (a *App) authPause(serverURL, source string) *authguard.Pause {
	return a.authGuard().Check(serverURL, source)
}

// recordAuthFailure 只在凭据错误或账号锁定时暂停该凭据版本的自动登录，并返回新的暂停状态。
func (a *App) recordAuthFailure(serverURL, source string, connErr *connection.Error) *authguard.Pause {
	if connErr == nil || !isAuthFailureCode(connErr.Code) {
		return nil
	}
	guard := a.authGuard()
	guard.Failed(serverURL, source, connErr.Code, connErr.Message, connErr.RetryAfterSeconds)
	return guard.Pause(serverURL)
}

// recordAuthSuccess 在凭据可用时解除暂停，让后台同步恢复正常。
func (a *App) recordAuthSuccess(serverURL, source string) {
	a.authGuard().Succeeded(serverURL, source)
}

func isAuthFailureCode(code string) bool {
	return code == connection.CodeInvalidPassword || code == connection.CodeAccountLocked
}

// authPauseError 把暂停状态转成连接错误，供连接测试与后台入口复用同一套提示与重试时间。
func authPauseError(pause *authguard.Pause, now time.Time) *connection.Error {
	if pause == nil {
		return nil
	}
	return &connection.Error{
		Code:              pause.Code,
		Message:           pause.Message,
		RetryAfterSeconds: pause.RetryAfter(now),
	}
}

// deviceTokenStore 用 DPAPI 保存设备会话令牌。
type deviceTokenStore struct {
	dir string
}

func (s deviceTokenStore) Load() (string, error) { return credentials.LoadDeviceToken(s.dir) }
func (s deviceTokenStore) Save(token string) error {
	return credentials.SaveDeviceToken(s.dir, token)
}
func (s deviceTokenStore) Delete() error { return credentials.DeleteDeviceToken(s.dir) }

// loadDeviceKey 读取或生成设备密钥；绑定后必须复用同一密钥。
func (a *App) loadDeviceKey() string {
	path := filepath.Join(a.dataDir, "device.key")
	if data, err := os.ReadFile(path); err == nil {
		if key := strings.TrimSpace(string(data)); key != "" {
			return key
		}
	}
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		a.logger.Warn("generate device key failed", "err", err)
		return a.instanceID
	}
	key := hex.EncodeToString(buffer)
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		a.logger.Warn("save device key failed", "err", err)
	}
	return key
}

/* ---------- 设备确认解绑（GAP-04） ---------- */

// ConfirmUnbind 由壳层给出本地队列/草稿的可信断言，再以当前设备会话确认解绑。
// 任一非空即本地阻断且不发网络请求；成功前先暂停同步，避免解绑吊销会话后的
// 401 自动重登/重绑（GAP-03 同键重绑 201）把设备立刻绑回去。
func (a *App) ConfirmUnbind(ctx context.Context) (any, error) {
	stats, err := a.db.QueueStats(ctx)
	if err != nil {
		return nil, err
	}
	hasDraft := strings.TrimSpace(a.settings.CaptureDraft()) != ""
	counts := map[string]any{
		"pending":    stats.ByState[localdb.StatePending],
		"submitting": stats.ByState[localdb.StateSubmitting],
		"failed":     stats.ByState[localdb.StateFailed],
		"conflict":   stats.ByState[localdb.StateConflict],
		"total":      stats.Total,
	}
	// 本地阻断口径与 D-7 §2.12.1 modules.setEnabled 一致：不发请求，数据原样保留。
	blocked := func() map[string]any {
		return map[string]any{
			"confirmed":    false,
			"blocked":      true,
			"reason":       "LOCAL_DATA_PENDING",
			"pendingCount": stats.Total,
			"counts":       counts,
			"hasDraft":     hasDraft,
		}
	}
	if stats.Total > 0 || hasDraft {
		return blocked(), nil
	}

	serverURL, token, reason := a.deviceSession()
	if reason != "" {
		return map[string]any{
			"confirmed": false,
			"reason":    reason,
			"message":   deviceSessionReasonText(reason),
		}, nil
	}

	if a.engine != nil {
		a.engine.Pause()
	}
	// 失败一律恢复同步；成功保持暂停并持久化解绑态。
	resume := func() {
		if a.engine != nil {
			a.engine.Resume()
		}
		a.emitSyncState()
	}

	if err := a.conn.ConfirmUnbind(ctx, serverURL, token, true, true); err != nil {
		resume()
		connErr := connection.AsError(err)
		switch connErr.Code {
		case connection.CodeLocalDataPending:
			// 服务端否决本地断言：同一积压引导，不展示原始码。
			return blocked(), nil
		case connection.CodeUnbindNotPending:
			return map[string]any{
				"confirmed": false,
				"reason":    "UNBIND_NOT_PENDING",
				"message":   connErr.Message,
			}, nil
		default:
			a.recordAuthFailure(serverURL, "device.confirmUnbind", connErr)
			return map[string]any{
				"confirmed": false,
				"reason":    connErr.Code,
				"message":   connErr.Message,
			}, nil
		}
	}

	// 204：服务端已吊销该设备全部会话，清本地令牌并保持停止自动同步。
	if err := credentials.DeleteDeviceToken(a.dataDir); err != nil {
		a.logger.Warn("delete device token after unbind failed", "err", err)
	}
	if err := a.settings.SetDeviceUnbound(true); err != nil {
		// 服务端已生效；进程内仍保持暂停，但重启后可能重新绑定，必须显式告知用户。
		a.logger.Error("persist device unbind state failed", "err", err)
		a.emitSyncState()
		return map[string]any{
			"confirmed": true,
			"warning":   "解绑已在服务端生效，但本地解绑状态保存失败；重启客户端后请先确认是否已解绑",
		}, nil
	}
	a.logger.Info("device unbind confirmed", "serverUrl", serverURL)
	a.emitSyncState()
	return map[string]any{"confirmed": true}, nil
}

// deviceSession 返回确认解绑所需的连接信息与设备会话令牌；reason 非空表示当前不可调用。
func (a *App) deviceSession() (string, string, string) {
	serverURL := ""
	if a.settings != nil {
		serverURL = strings.TrimSpace(a.settings.Snapshot().ServerURL)
	}
	if serverURL == "" {
		return "", "", "unconfigured"
	}
	if a.conn == nil {
		return "", "", "unavailable"
	}
	token, err := credentials.LoadDeviceToken(a.dataDir)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", "", "device_session_missing"
	}
	return serverURL, token, ""
}

func deviceSessionReasonText(reason string) string {
	switch reason {
	case "unconfigured":
		return "尚未配置服务连接，无法确认解绑"
	case "unavailable":
		return "连接客户端未就绪，暂不能确认解绑"
	case "device_session_missing":
		return "本机没有有效的设备会话，请在设置页重新绑定后再确认解绑"
	default:
		return "暂不能确认解绑"
	}
}

func (a *App) TestConnection(ctx context.Context, serverURL, password string) (any, error) {
	usingSaved := false
	if password == "" {
		stored, err := credentials.Load(a.dataDir)
		switch {
		case err == nil:
			// 用户留空表示沿用已保存密码（设置页占位文案同义）。
			password = stored
			usingSaved = true
		case !errors.Is(err, credentials.ErrNotFound):
			return nil, &bridge.Error{Code: "credential_error", Message: "读取已保存密码失败", Err: err}
		}
		// 无已保存密码时不要求输入：D-7 §2.7 约束 1 允许只验证连通、版本与初始化状态。
	}

	// 已保存凭据处于暂停时直接返回暂停状态，不叠加登录请求。
	if usingSaved {
		if pause := a.authPause(serverURL, "settings.test"); pause != nil {
			return nil, authPauseError(pause, time.Now())
		}
	}

	result, err := a.conn.Test(ctx, serverURL, password)
	if err != nil {
		if usingSaved {
			if pause := a.recordAuthFailure(serverURL, "settings.test", connection.AsError(err)); pause != nil {
				return result, authPauseError(pause, time.Now())
			}
		}
		return result, err
	}
	if usingSaved {
		a.recordAuthSuccess(serverURL, "settings.test")
		// 手动验证通过即视为用户明确恢复，后台同步立即重试一次。
		a.wakeSync()
	}
	// D-7 §2.7：连接测试不写入任何设置；时区缓存由后续 /bootstrap 负责。
	// 离线状态只由同步引擎驱动，连接测试不参与推断。
	return result, nil
}

/* ---------- 模块开关 ---------- */

var moduleOrder = []string{"tasks", "finance", "health"}

// Modules 读取服务端模块开关；不可达时返回 available=false，供设置页置灰并说明原因。
func (a *App) Modules(ctx context.Context) (any, error) {
	items := a.moduleItems()
	serverURL, password, reason := a.moduleCredentials()
	if reason == "" && a.isOffline() {
		reason = "offline"
	}
	pauseMessage := ""
	if reason == "" {
		// 模块列表会用保存的凭据登录；暂停期间不得再消耗服务端失败次数。
		if pause := a.authPause(serverURL, "modules.list"); pause != nil {
			reason = pause.Code
			pauseMessage = pause.Message
		}
	}
	if reason != "" {
		message := moduleReasonText(reason)
		if pauseMessage != "" {
			message = pauseMessage
		}
		return map[string]any{
			"available": false,
			"reason":    reason,
			"message":   message,
			"items":     items,
		}, nil
	}

	listed, err := a.conn.ListModules(ctx, serverURL, password)
	if err != nil {
		connErr := connection.AsError(err)
		a.recordAuthFailure(serverURL, "modules.list", connErr)
		return map[string]any{
			"available": false,
			"reason":    connErr.Code,
			"message":   connErr.Message,
			"items":     items,
		}, nil
	}
	a.recordAuthSuccess(serverURL, "modules.list")
	a.storeModules(listed)
	return map[string]any{"available": true, "items": a.moduleItems()}, nil
}

// SetModuleEnabled 提交模块开关。停用前检查本地队列与草稿；失败以服务端响应为准，不做本地乐观更新。
// force=true 表示用户已明确放弃本地未同步内容，跳过队列/草稿阻断（AC-FR09-05）。
func (a *App) SetModuleEnabled(ctx context.Context, module string, enabled bool, force ...bool) (any, error) {
	module = strings.TrimSpace(module)
	switch module {
	case "tasks", "finance", "health":
	default:
		return nil, &bridge.Error{Code: "invalid_params", Message: "模块标识不合法"}
	}

	forced := len(force) > 0 && force[0]
	if !enabled && !forced {
		stats, err := a.db.QueueStats(ctx)
		if err != nil {
			return nil, err
		}
		hasDraft := strings.TrimSpace(a.settings.CaptureDraft()) != ""
		if stats.Total > 0 || hasDraft {
			return map[string]any{
				"applied":      false,
				"blocked":      true,
				"reason":       "LOCAL_DATA_PENDING",
				"message":      modulePendingText(stats.Total, hasDraft),
				"pendingCount": stats.Total,
				"hasDraft":     hasDraft,
				"items":        a.moduleItems(),
			}, nil
		}
	}

	serverURL, password, reason := a.moduleCredentials()
	if reason == "" && a.isOffline() {
		reason = "offline"
	}
	pauseMessage := ""
	if reason == "" {
		if pause := a.authPause(serverURL, "modules.set"); pause != nil {
			reason = pause.Code
			pauseMessage = pause.Message
		}
	}
	if reason != "" {
		message := moduleReasonText(reason)
		if pauseMessage != "" {
			message = pauseMessage
		}
		return map[string]any{
			"applied": false,
			"reason":  reason,
			"message": message,
			"items":   a.moduleItems(),
		}, nil
	}

	setting, err := a.conn.UpdateModule(ctx, serverURL, password, module, enabled)
	if err != nil {
		connErr := connection.AsError(err)
		a.recordAuthFailure(serverURL, "modules.set", connErr)
		return map[string]any{
			"applied": false,
			"reason":  connErr.Code,
			"message": connErr.Message,
			"items":   a.moduleItems(),
		}, nil
	}
	a.recordAuthSuccess(serverURL, "modules.set")
	a.storeModules([]connection.ModuleSetting{setting})
	return map[string]any{"applied": true, "items": a.moduleItems()}, nil
}

// moduleCredentials 返回模块接口所需的连接信息；reason 非空表示当前不可调用。
func (a *App) moduleCredentials() (string, string, string) {
	serverURL := ""
	if a.settings != nil {
		serverURL = strings.TrimSpace(a.settings.Snapshot().ServerURL)
	}
	if serverURL == "" {
		return "", "", "unconfigured"
	}
	if a.conn == nil {
		return "", "", "unavailable"
	}
	password, err := credentials.Load(a.dataDir)
	if err != nil {
		if errors.Is(err, credentials.ErrNotFound) {
			return "", "", "unconfigured"
		}
		return "", "", "credential_error"
	}
	return serverURL, password, ""
}

func (a *App) moduleItems() []map[string]any {
	a.modulesMu.Lock()
	defer a.modulesMu.Unlock()

	items := make([]map[string]any, 0, len(moduleOrder))
	for _, module := range moduleOrder {
		item := map[string]any{"module": module, "enabled": nil, "updatedAt": nil}
		if setting, ok := a.modulesCache[module]; ok {
			item["enabled"] = setting.Enabled
			if setting.UpdatedAt != "" {
				item["updatedAt"] = setting.UpdatedAt
			}
		}
		items = append(items, item)
	}
	return items
}

func (a *App) storeModules(settings []connection.ModuleSetting) {
	a.modulesMu.Lock()
	defer a.modulesMu.Unlock()

	if a.modulesCache == nil {
		a.modulesCache = make(map[string]connection.ModuleSetting, len(settings))
	}
	ctx := context.Background()
	for _, setting := range settings {
		if setting.Module == "" {
			continue
		}
		a.modulesCache[setting.Module] = setting
		updatedAt := time.Now().UTC()
		if parsed, err := time.Parse(time.RFC3339Nano, setting.UpdatedAt); err == nil {
			updatedAt = parsed.UTC()
		}
		if a.db != nil {
			if err := a.db.UpsertLocalModule(ctx, setting.Module, setting.Enabled, updatedAt); err != nil {
				a.logger.Warn("persist local module failed", "module", setting.Module, "err", err)
			}
		}
	}
}

// loadModulesFromDB 在启动时用本地投影恢复最近一次同步的模块开关（AC-FR09-04）。
func (a *App) loadModulesFromDB() {
	if a.db == nil {
		return
	}
	items, err := a.db.ListLocalModules(context.Background())
	if err != nil {
		a.logger.Warn("load local modules failed", "err", err)
		return
	}
	a.modulesMu.Lock()
	defer a.modulesMu.Unlock()
	next := make(map[string]connection.ModuleSetting, len(items))
	for _, item := range items {
		next[item.Module] = connection.ModuleSetting{
			Module:    item.Module,
			Enabled:   item.Enabled,
			UpdatedAt: item.UpdatedAt.UTC().Format(time.RFC3339Nano),
		}
	}
	a.modulesCache = next
}

func moduleReasonText(reason string) string {
	switch reason {
	case "unconfigured":
		return "尚未配置服务连接，模块开关不可用"
	case "unavailable":
		return "连接客户端未就绪，模块开关不可用"
	case "credential_error":
		return "读取已保存密码失败，模块开关不可用"
	case "offline":
		return "当前离线，不能修改模块开关"
	case connection.CodeUnreachable:
		return "服务不可达，离线状态下不能修改模块开关"
	case connection.CodeInvalidPassword:
		return "访问密码错误，后台已暂停自动认证；请先更新访问密码"
	case connection.CodeAccountLocked:
		return "账号已锁定，后台已暂停自动认证；请稍后重试"
	default:
		return "模块开关暂不可用"
	}
}

func modulePendingText(pending int, hasDraft bool) string {
	switch {
	case pending > 0 && hasDraft:
		return "本地还有未同步的数据和未清空的草稿，停用前请先处理"
	case pending > 0:
		return "本地还有未同步的数据，停用前请先同步完成"
	default:
		return "本地还有未清空的捕获草稿，停用前请先清空"
	}
}

func (a *App) SetAutostart(enabled bool) (bool, error) {
	exePath, err := os.Executable()
	if err != nil {
		return a.settings.Snapshot().Autostart, &bridge.Error{Code: "autostart_failed", Message: "无法确定客户端路径", Err: err}
	}

	if enabled {
		err = autostart.Enable(exePath)
	} else {
		err = autostart.Disable()
	}
	if err != nil {
		a.setAutostartError(err.Error())
		return a.settings.Snapshot().Autostart, &bridge.Error{Code: "autostart_failed", Message: "开机自启设置失败", Err: err}
	}

	if err := a.settings.SetAutostart(enabled); err != nil {
		a.setAutostartError(err.Error())
		return a.settings.Snapshot().Autostart, &bridge.Error{Code: "settings_error", Message: "保存开机自启设置失败", Err: err}
	}
	a.setAutostartError("")
	return enabled, nil
}

func (a *App) SetHotkey(text string) (string, bool, error) {
	spec, err := hotkey.Parse(text)
	if err != nil {
		return "", false, &bridge.Error{Code: "invalid_hotkey", Message: "快捷键格式不正确", Err: err}
	}
	if a.shell == nil {
		return "", false, &bridge.Error{Code: "hotkey_unavailable", Message: "托盘/热键未启动"}
	}
	if err := a.shell.SetHotkey(spec); err != nil {
		// 注册失败时保留旧热键（D-7 §2.8）。
		return a.shell.HotkeyText(), false, &bridge.Error{Code: "hotkey_conflict", Message: "快捷键注册失败", Err: err}
	}
	if err := a.settings.SetHotkey(spec.Text); err != nil {
		return spec.Text, true, &bridge.Error{Code: "settings_error", Message: "保存快捷键失败", Err: err}
	}
	return spec.Text, true, nil
}

/* ---------- 离线捕获与队列 ---------- */

// RetryFailed 将失败队列重新置为待提交；冲突项保持不动，同步进行中返回 running。
func (a *App) RetryFailed(ctx context.Context) (int, bool, error) {
	stats, err := a.db.QueueStats(ctx)
	if err != nil {
		return 0, false, err
	}
	if stats.ByState[localdb.StateSubmitting] > 0 {
		return 0, true, nil
	}
	count, err := a.db.RetryFailed(ctx)
	if err != nil {
		return 0, false, err
	}
	// 用户明确点“手动重试”才允许对同一凭据重新认证一次；
	// 账号锁定期间仍按服务端等待时间处理，避免重试把可重试时间越推越远。
	if a.authPausedCode() != connection.CodeAccountLocked {
		a.authGuard().Clear("user.retry")
	}
	a.refreshSyncStatus()
	a.wakeSync()
	return count, false, nil
}

// CaptureParse 生成捕获预览，不产生写入。在线时走服务端解析，不可达时回落本地。
// selection 可携带用户在歧义选项里选中的工作区/项目（CR-007 消歧）。
func (a *App) CaptureParse(ctx context.Context, text string, selection ...capture.Selection) (any, error) {
	result, err := a.parseCapture(ctx, text)
	if err != nil {
		return nil, mapCaptureError(err)
	}
	a.applyCaptureSelection(ctx, &result, firstSelection(selection))
	return result, nil
}

func firstSelection(selection []capture.Selection) capture.Selection {
	if len(selection) == 0 {
		return capture.Selection{}
	}
	return selection[0]
}

// parseCapture 优先使用服务端 /capture/parse；仅网络不可达或无连接配置时回落本地简化解析。
// 本地结果标注为待确认，但提交仍只写入本地队列。
func (a *App) parseCapture(ctx context.Context, text string) (capture.Result, error) {
	local := func() (capture.Result, error) {
		result, err := capture.Parse(text, time.Now(), a.captureLocation())
		if err != nil {
			return capture.Result{}, err
		}
		result.Source = "local"
		result.PendingConfirmation = true
		// GAP-01 W4：离线按 local_modules 最近投影判定模块可用性，避免入队必然失败的行。
		result.ModuleEnabled = a.captureModuleEnabled(ctx, result.Module)
		if !result.ModuleEnabled {
			result.Complete = false
			result.Note = "capture.module_disabled"
		}
		return result, nil
	}

	serverURL := ""
	if a.settings != nil {
		serverURL = strings.TrimSpace(a.settings.Snapshot().ServerURL)
	}
	if serverURL == "" || a.conn == nil || !credentials.Exists(a.dataDir) {
		return local()
	}
	password, err := credentials.Load(a.dataDir)
	if err != nil {
		return local()
	}
	// 凭据已暂停时不再自动登录，直接回落本地解析，保证捕获仍可用。
	if pause := a.authPause(serverURL, "capture.parse"); pause != nil {
		a.logger.Info("capture parse falls back to local: auth paused",
			"code", pause.Code, "source", pause.Source)
		return local()
	}

	parsed, err := a.conn.ParseCapture(ctx, serverURL, password, text)
	if err != nil {
		connErr := connection.AsError(err)
		if isAuthFailureCode(connErr.Code) {
			a.recordAuthFailure(serverURL, "capture.parse", connErr)
			a.logger.Warn("capture parse paused after auth failure",
				"code", connErr.Code, "credential", "saved")
			return local()
		}
		if connErr.Code == connection.CodeUnreachable || connErr.Code == connection.CodeUninitialized {
			// 未初始化与不可达一样拿不到服务端解析：回落本地草稿，且不登记暂停。
			a.logger.Warn("capture parse fallback to local", "code", connErr.Code, "err", err)
			return local()
		}
		return capture.Result{}, err
	}
	a.recordAuthSuccess(serverURL, "capture.parse")
	return mapServerCapture(parsed)
}

func mapServerCapture(parsed connection.CaptureParseResult) (capture.Result, error) {
	result := capture.Result{
		Raw:           parsed.Raw,
		Module:        parsed.Module,
		Missing:       append([]string{}, parsed.Missing...),
		Ambiguous:     make([]capture.Ambiguous, 0, len(parsed.Ambiguous)),
		ModuleEnabled: parsed.ModuleEnabled,
		Source:        "server",
	}
	for _, item := range parsed.Ambiguous {
		options := make([]capture.AmbiguousOption, 0, len(item.Options))
		for _, option := range item.Options {
			options = append(options, capture.AmbiguousOption{Value: option.Value, Label: option.Label})
		}
		result.Ambiguous = append(result.Ambiguous, capture.Ambiguous{Field: item.Field, Options: options})
	}

	switch parsed.Module {
	case "tasks":
		var fields capture.TaskFields
		if len(parsed.Fields) > 0 {
			if err := json.Unmarshal(parsed.Fields, &fields); err != nil {
				return capture.Result{}, fmt.Errorf("解析服务端任务字段失败：%w", err)
			}
		}
		result.Fields = fields
		if fields.ProjectID == nil || strings.TrimSpace(*fields.ProjectID) == "" {
			if fields.ProjectName != nil && strings.TrimSpace(*fields.ProjectName) != "" {
				// 只有项目名、没有 projectId 时仍需按 CR-007 消歧，不做猜测。
				result.Unresolved = []string{"projectName"}
			}
		}
	case "finance":
		var fields capture.FinanceFields
		if len(parsed.Fields) > 0 {
			if err := json.Unmarshal(parsed.Fields, &fields); err != nil {
				return capture.Result{}, fmt.Errorf("解析服务端财务字段失败：%w", err)
			}
		}
		result.Fields = fields
		result.Note = "capture.server.finance_preview_only"
	case "health":
		var fields capture.HealthFields
		if len(parsed.Fields) > 0 {
			if err := json.Unmarshal(parsed.Fields, &fields); err != nil {
				return capture.Result{}, fmt.Errorf("解析服务端健康字段失败：%w", err)
			}
		}
		result.Fields = fields
		result.Note = "capture.server.health_preview_only"
	default:
		return capture.Result{}, fmt.Errorf("服务端返回未知模块：%s", parsed.Module)
	}

	result.Complete = parsed.ModuleEnabled && parsed.Module == "tasks" &&
		len(result.Missing) == 0 && len(result.Ambiguous) == 0 && len(result.Unresolved) == 0
	if !parsed.ModuleEnabled {
		result.Note = "capture.module_disabled"
	}
	return result, nil
}

// applyCaptureSelection 把用户选择或服务端返回的 projectId 落到预览：
// 有 projectId 即视为已消歧；只有项目名时按工作区/全局查询唯一匹配。
func (a *App) applyCaptureSelection(ctx context.Context, result *capture.Result, selection capture.Selection) {
	if result == nil || result.Module != "tasks" {
		return
	}
	fields, ok := result.Fields.(capture.TaskFields)
	if !ok {
		return
	}
	workspaceID := strings.TrimSpace(selection.WorkspaceID)
	if workspaceID != "" {
		fields.WorkspaceID = &workspaceID
	}
	if projectID := strings.TrimSpace(selection.ProjectID); projectID != "" {
		fields.ProjectID = &projectID
	}
	if fields.ProjectID == nil || strings.TrimSpace(*fields.ProjectID) == "" {
		if fields.ProjectName == nil || strings.TrimSpace(*fields.ProjectName) == "" {
			result.Fields = fields
			return
		}
		projectID := a.lookupProjectID(ctx, *fields.ProjectName, workspaceID)
		if projectID == "" {
			result.Fields = fields
			return
		}
		fields.ProjectID = &projectID
	}
	result.Unresolved = removeField(result.Unresolved, "projectName")
	filtered := make([]capture.Ambiguous, 0, len(result.Ambiguous))
	for _, item := range result.Ambiguous {
		if item.Field != "projectName" {
			filtered = append(filtered, item)
		}
	}
	result.Ambiguous = filtered
	result.Fields = fields
	result.Complete = result.ModuleEnabled && len(result.Missing) == 0 &&
		len(result.Ambiguous) == 0 && len(result.Unresolved) == 0
}

// lookupProjectID 在指定工作区（或全局）内按名称找到唯一项目；歧义或无匹配返回空。
func (a *App) lookupProjectID(ctx context.Context, name, workspaceID string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	serverURL := ""
	if a.settings != nil {
		serverURL = strings.TrimSpace(a.settings.Snapshot().ServerURL)
	}
	if serverURL == "" || a.conn == nil {
		return ""
	}
	password, err := credentials.Load(a.dataDir)
	if err != nil {
		return ""
	}
	// 项目查询同样会登录；暂停期间直接返回空，不追加认证请求。
	if pause := a.authPause(serverURL, "capture.lookupProject"); pause != nil {
		a.logger.Info("project lookup skipped: auth paused", "code", pause.Code)
		return ""
	}
	projects, err := a.conn.ListProjects(ctx, serverURL, password, workspaceID)
	if err != nil {
		connErr := connection.AsError(err)
		a.recordAuthFailure(serverURL, "capture.lookupProject", connErr)
		a.logger.Warn("lookup project failed", "err", err)
		return ""
	}
	a.recordAuthSuccess(serverURL, "capture.lookupProject")
	matched := ""
	for _, project := range projects {
		if project.DeletedAt != nil {
			continue
		}
		if strings.TrimSpace(project.Name) != name {
			continue
		}
		if matched != "" && matched != project.ID {
			return ""
		}
		matched = project.ID
	}
	return matched
}

func removeField(values []string, target string) []string {
	if len(values) == 0 {
		return values
	}
	filtered := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			filtered = append(filtered, value)
		}
	}
	return filtered
}

func mapCaptureError(err error) error {
	if err == nil {
		return nil
	}
	var connErr *connection.Error
	if errors.As(err, &connErr) {
		return &bridge.Error{Code: connErr.Code, Message: connErr.Message, Err: err}
	}
	if errors.Is(err, capture.ErrTextTooLong) || errors.Is(err, capture.ErrTitleTooLong) ||
		errors.Is(err, capture.ErrInvalidFields) {
		return &bridge.Error{Code: "invalid_capture", Message: err.Error(), Err: err}
	}
	return &bridge.Error{Code: "capture_failed", Message: "捕获解析失败", Err: err}
}

// CaptureCommit 完整且无歧义时写入 sync_queue；否则保留单草稿（AC-FR04-07/11）。
// selection 用于消歧项目名到具体工作区/项目（CR-007）。
func (a *App) CaptureCommit(ctx context.Context, text string, selection ...capture.Selection) (any, error) {
	return a.CaptureCommitWithOptions(ctx, text, capture.CommitOptions{Selection: firstSelection(selection)})
}

// CaptureCommitWithOptions 是 capture.commit 的完整实现（GAP-01 W1-W3）：
// 提供 Fields 时不再重解析文本、不发起网络请求；提供 ClientOperationID 时按该 id 幂等。
func (a *App) CaptureCommitWithOptions(ctx context.Context, text string, options capture.CommitOptions) (any, error) {
	pendingCount := func() int {
		stats, statsErr := a.db.QueueStats(ctx)
		if statsErr != nil {
			return 0
		}
		return stats.ByState[localdb.StatePending] + stats.ByState[localdb.StateConflict]
	}

	var result capture.Result
	var payload capture.TaskCreatePayload

	if options.Fields != nil {
		fields := *options.Fields
		a.applyTaskSelection(&fields, options.Selection)
		built, buildErr := capture.BuildTaskPayload(fields)
		if buildErr != nil {
			return nil, mapCaptureError(buildErr)
		}
		payload = built
		enabled := a.captureModuleEnabled(ctx, "tasks")
		result = capture.Result{
			Raw:           text,
			Module:        "tasks",
			Fields:        fields,
			Missing:       []string{},
			Ambiguous:     []capture.Ambiguous{},
			ModuleEnabled: enabled,
			Complete:      enabled,
			Source:        "local",
		}
		switch {
		case !enabled:
			result.Note = "capture.module_disabled"
		case fields.ProjectID == nil && fields.ProjectName != nil && strings.TrimSpace(*fields.ProjectName) != "":
			// 离线无法确认项目唯一性：仍按 D-7 §2.11 保留草稿，不做猜测。
			result.Complete = false
			result.Unresolved = []string{"projectName"}
			result.Note = "capture.local.draft_only"
		}
	} else {
		parsed, parseErr := a.parseCapture(ctx, text)
		if parseErr != nil {
			return nil, mapCaptureError(parseErr)
		}
		a.applyCaptureSelection(ctx, &parsed, options.Selection)
		result = parsed
		if parsed.Complete {
			built, ok := parsed.TaskPayload()
			if !ok {
				result.Complete = false
			} else {
				payload = built
			}
		}
	}

	if !result.Complete {
		if strings.TrimSpace(text) != "" {
			if saveErr := a.settings.SetCaptureDraft(text); saveErr != nil {
				a.logger.Warn("save capture draft failed", "err", saveErr)
			}
		}
		return map[string]any{
			"queued":       false,
			"draft":        true,
			"preview":      result,
			"pendingCount": pendingCount(),
		}, nil
	}

	clientOperationID := strings.TrimSpace(options.ClientOperationID)
	if clientOperationID != "" {
		existing, found, queryErr := a.db.OperationByClientOperationID(ctx, clientOperationID)
		if queryErr != nil {
			return nil, &bridge.Error{Code: "queue_failed", Message: "查询本地队列失败", Err: queryErr}
		}
		if found {
			// 同一笔提交的重试：返回既有操作摘要，不新增队列行。
			a.logger.Info("capture deduplicated", "clientOperationId", clientOperationID, "tempId", existing.TempID)
			return map[string]any{
				"queued":       true,
				"duplicate":    true,
				"preview":      result,
				"pendingCount": pendingCount(),
				"operation": map[string]any{
					"clientOperationId": existing.ClientOperationID,
					"entityType":        existing.EntityType,
					"action":            existing.Action,
					"entityId":          existing.EntityID,
					"tempId":            existing.TempID,
				},
			}, nil
		}
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, &bridge.Error{Code: "queue_failed", Message: "序列化捕获失败", Err: err}
	}

	batchID, err := capture.NewBatchID()
	if err != nil {
		return nil, &bridge.Error{Code: "queue_failed", Message: "生成批次标识失败", Err: err}
	}
	operationID := clientOperationID
	if operationID == "" {
		operationID, err = capture.NewUUID()
		if err != nil {
			return nil, &bridge.Error{Code: "queue_failed", Message: "生成操作标识失败", Err: err}
		}
	}
	tempID, err := capture.NewTempID()
	if err != nil {
		return nil, &bridge.Error{Code: "queue_failed", Message: "生成临时标识失败", Err: err}
	}

	if _, err := a.db.Enqueue(ctx, localdb.Operation{
		BatchID:           batchID,
		ClientOperationID: operationID,
		EntityType:        "task",
		Action:            "create",
		EntityID:          tempID,
		TempID:            tempID,
		Origin:            "windows_capture",
		Payload:           data,
		State:             localdb.StatePending,
	}); err != nil {
		if saveErr := a.settings.SetCaptureDraft(text); saveErr != nil {
			a.logger.Warn("save capture draft failed", "err", saveErr)
		}
		return map[string]any{
			"queued":       false,
			"draft":        true,
			"preview":      result,
			"error":        "写入本地队列失败",
			"pendingCount": pendingCount(),
		}, nil
	}

	a.rememberCapturedTask(ctx, tempID, payload)
	if err := a.settings.ClearCaptureDraft(); err != nil {
		a.logger.Warn("clear capture draft failed", "err", err)
	}
	a.refreshSyncStatus()
	a.wakeSync()
	a.logger.Info("capture queued", "clientOperationId", operationID, "tempId", tempID)
	return map[string]any{
		"queued":       true,
		"preview":      result,
		"pendingCount": pendingCount(),
		"operation": map[string]any{
			"clientOperationId": operationID,
			"entityType":        "task",
			"action":            "create",
			"entityId":          tempID,
			"tempId":            tempID,
		},
	}, nil
}

// applyTaskSelection 把显式选择的项目/工作区覆盖到确认后的任务字段（GAP-01 W2）。
func (a *App) applyTaskSelection(fields *capture.TaskFields, selection capture.Selection) {
	if fields == nil {
		return
	}
	if workspaceID := strings.TrimSpace(selection.WorkspaceID); workspaceID != "" {
		fields.WorkspaceID = &workspaceID
	}
	if projectID := strings.TrimSpace(selection.ProjectID); projectID != "" {
		fields.ProjectID = &projectID
	}
	if fields.ProjectID != nil && strings.TrimSpace(*fields.ProjectID) == "" {
		fields.ProjectID = nil
	}
	if fields.WorkspaceID != nil && strings.TrimSpace(*fields.WorkspaceID) == "" {
		fields.WorkspaceID = nil
	}
}

// captureModuleEnabled 读取 local_modules 最近投影；未知或读取失败按启用处理（GAP-01 W4）。
func (a *App) captureModuleEnabled(ctx context.Context, module string) bool {
	if a.db == nil || strings.TrimSpace(module) == "" {
		return true
	}
	enabled, known, err := a.db.ModuleEnabled(ctx, module)
	if err != nil {
		if a.logger != nil {
			a.logger.Warn("read local module state failed", "module", module, "err", err)
		}
		return true
	}
	if !known {
		return true
	}
	return enabled
}

func (a *App) CaptureDraft() string {
	return a.settings.CaptureDraft()
}

func (a *App) SaveCaptureDraft(text string) error {
	return a.settings.SetCaptureDraft(text)
}

func (a *App) ClearCaptureDraft() error {
	return a.settings.ClearCaptureDraft()
}

// ListLocalTasks 返回 /sync 就绪前的本地任务投影（不含已删除）。
func (a *App) ListLocalTasks(ctx context.Context) (any, error) {
	tasks, err := a.db.ListLocalTasks(ctx, false)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(tasks))
	for _, task := range tasks {
		items = append(items, map[string]any{
			"taskId":      task.TaskID,
			"title":       task.Title,
			"dueDate":     task.DueDate,
			"dueTime":     task.DueTime,
			"priority":    task.Priority,
			"projectName": task.ProjectName,
			"status":      task.Status,
			"updatedAt":   task.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	return map[string]any{"items": items, "total": len(items)}, nil
}

// SetLocalTaskStatus 更新任务状态；完成/删除会同步撤销 reminder_tasks 的提醒。
func (a *App) SetLocalTaskStatus(ctx context.Context, taskID, status string) (any, error) {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, &bridge.Error{Code: "invalid_params", Message: "缺少任务标识"}
	}
	switch status {
	case localdb.ReminderStatusActive, localdb.ReminderStatusCompleted, localdb.ReminderStatusDeleted:
	default:
		return nil, &bridge.Error{Code: "invalid_status", Message: "任务状态不合法"}
	}

	if status == localdb.ReminderStatusDeleted {
		if err := a.enqueueTaskDelete(ctx, taskID); err != nil {
			if errors.Is(err, localdb.ErrNotFound) {
				return nil, &bridge.Error{Code: "task_not_found", Message: "任务不存在"}
			}
			return nil, err
		}
		if err := a.db.SetLocalTaskStatus(ctx, taskID, status); err != nil {
			if errors.Is(err, localdb.ErrNotFound) {
				return nil, &bridge.Error{Code: "task_not_found", Message: "任务不存在"}
			}
			return nil, err
		}
		a.refreshSyncStatus()
		a.wakeSync()
		a.logger.Info("local task status changed", "taskId", taskID, "status", status, "queued", true)
		return map[string]any{"taskId": taskID, "status": status, "queued": true}, nil
	}

	task, err := a.db.GetLocalTask(ctx, taskID)
	if err != nil {
		if errors.Is(err, localdb.ErrNotFound) {
			return nil, &bridge.Error{Code: "task_not_found", Message: "任务不存在"}
		}
		return nil, err
	}
	if task.Status == status {
		return map[string]any{"taskId": taskID, "status": status, "queued": false}, nil
	}

	var completedAt *string
	if status == localdb.ReminderStatusCompleted {
		now := time.Now().UTC().Format(time.RFC3339)
		completedAt = &now
	}
	queued, err := a.enqueueTaskStatus(ctx, task, status, completedAt)
	if err != nil {
		return nil, err
	}
	if err := a.db.SetLocalTaskStatusAndCompleted(ctx, taskID, status, completedAt); err != nil {
		if errors.Is(err, localdb.ErrNotFound) {
			return nil, &bridge.Error{Code: "task_not_found", Message: "任务不存在"}
		}
		return nil, err
	}
	if queued {
		a.refreshSyncStatus()
		a.wakeSync()
	}
	a.logger.Info("local task status changed", "taskId", taskID, "status", status, "queued", queued)
	return map[string]any{"taskId": taskID, "status": status, "queued": queued}, nil
}

// enqueueTaskStatus 把完成/恢复按全量 update 入队（CR-007）。
// create 仍待提交时复用临时 id 并跟随 create 同批，由服务端回填后再应用。
func (a *App) enqueueTaskStatus(ctx context.Context, task localdb.LocalTask, status string, completedAt *string) (bool, error) {
	entityID := task.TaskID
	baseVersion := task.Version
	if create, found, err := a.db.PendingOperationForEntity(ctx, "task", task.TaskID, "create"); err != nil {
		return false, err
	} else if found {
		entityID = create.EntityID
		baseVersion = int64Ptr(1)
	}
	if baseVersion == nil {
		// 从未同步且没有待提交 create，无法构造版本化 update；只保留本地状态。
		return false, nil
	}

	payload := capture.TaskUpdatePayload{
		Title:           task.Title,
		DueDate:         optionalString(task.DueDate),
		DueTime:         optionalString(task.DueTime),
		Priority:        task.Priority,
		ProjectID:       task.ProjectID,
		Notes:           task.Notes,
		RecurrenceRule:  task.RecurrenceRule,
		RecurrenceUntil: task.RecurrenceUntil,
		SeriesID:        task.SeriesID,
		Status:          status,
		CompletedAt:     completedAt,
	}
	if strings.TrimSpace(payload.Priority) == "" {
		payload.Priority = "none"
	}
	if strings.TrimSpace(payload.RecurrenceRule) == "" {
		payload.RecurrenceRule = "none"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return false, &bridge.Error{Code: "queue_failed", Message: "生成任务更新载荷失败", Err: err}
	}
	batchID, err := capture.NewBatchID()
	if err != nil {
		return false, &bridge.Error{Code: "queue_failed", Message: "生成批次标识失败", Err: err}
	}
	operationID, err := capture.NewUUID()
	if err != nil {
		return false, &bridge.Error{Code: "queue_failed", Message: "生成操作标识失败", Err: err}
	}
	if _, err := a.db.Enqueue(ctx, localdb.Operation{
		BatchID:           batchID,
		ClientOperationID: operationID,
		EntityType:        "task",
		Action:            "update",
		EntityID:          entityID,
		BaseVersion:       baseVersion,
		Origin:            "windows_detail",
		Payload:           body,
		State:             localdb.StatePending,
	}); err != nil {
		return false, err
	}
	a.logger.Info("task status queued", "taskId", task.TaskID, "status", status,
		"entityId", entityID, "clientOperationId", operationID)
	return true, nil
}

func optionalString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func int64Ptr(value int64) *int64 {
	return &value
}

// enqueueTaskDelete 让删除进入同步队列：
//   - 若 create 仍为 pending，撤销该 create 并只在本地删除；
//   - 已同步（有服务端版本）时入队 delete，带 baseVersion；
//   - 从未同步过的本地任务只做本地删除。
//
// 完成状态无法经 /sync 表达（syncTaskPayload 不含 status/completedAt），仅本地生效，已登记契约缺口。
func (a *App) enqueueTaskDelete(ctx context.Context, taskID string) error {
	task, err := a.db.GetLocalTask(ctx, taskID)
	if err != nil {
		return err
	}
	if _, found, err := a.db.PendingOperationForEntity(ctx, "task", taskID, "delete"); err != nil {
		return err
	} else if found {
		return nil
	}
	if create, found, err := a.db.PendingOperationForEntity(ctx, "task", taskID, "create"); err != nil {
		return err
	} else if found {
		// create 尚未落服务端：撤销 create，同时丢弃挂在该临时实体上的状态更新。
		ops, _, err := a.db.ListQueue(ctx, 200, 0)
		if err != nil {
			return err
		}
		for _, op := range ops {
			if op.EntityID != create.EntityID || op.Action == "create" {
				continue
			}
			if err := a.db.DeleteOperation(ctx, op.ID); err != nil {
				return err
			}
		}
		if create.State == localdb.StatePending {
			return a.db.DeleteOperation(ctx, create.ID)
		}
		// create 正在提交，等回填后再由下次删除操作处理。
		return nil
	}
	if task.Version == nil || strings.HasPrefix(task.TaskID, "tmp_") {
		return nil
	}
	// delete 覆盖同一实体的待提交 update，避免删除后又推送过期状态。
	if ops, _, err := a.db.ListQueue(ctx, 200, 0); err != nil {
		return err
	} else {
		for _, op := range ops {
			if op.EntityType == "task" && op.EntityID == task.TaskID &&
				op.Action == "update" && op.State == localdb.StatePending {
				if err := a.db.DeleteOperation(ctx, op.ID); err != nil {
					return err
				}
			}
		}
	}

	batchID, err := capture.NewBatchID()
	if err != nil {
		return &bridge.Error{Code: "queue_failed", Message: "生成批次标识失败", Err: err}
	}
	operationID, err := capture.NewUUID()
	if err != nil {
		return &bridge.Error{Code: "queue_failed", Message: "生成操作标识失败", Err: err}
	}
	if _, err := a.db.Enqueue(ctx, localdb.Operation{
		BatchID:           batchID,
		ClientOperationID: operationID,
		EntityType:        "task",
		Action:            "delete",
		EntityID:          taskID,
		BaseVersion:       task.Version,
		State:             localdb.StatePending,
	}); err != nil {
		return err
	}
	a.logger.Info("task delete queued", "taskId", taskID, "clientOperationId", operationID)
	return nil
}

// ResolveConflict 处理 D-7 冲突二选一：
//   - keep=local：保留本地内容，用最新服务端版本重定基后重新入队推送；
//   - keep=server：放弃本地操作，直接移出冲突行。
func (a *App) ResolveConflict(ctx context.Context, entityType, entityID, keep string) (any, error) {
	entityType = strings.TrimSpace(entityType)
	entityID = strings.TrimSpace(entityID)
	keep = strings.TrimSpace(keep)
	if entityType == "" || entityID == "" {
		return nil, &bridge.Error{Code: "invalid_params", Message: "entityType 与 entityId 不能为空"}
	}
	if keep != "local" && keep != "server" {
		return nil, &bridge.Error{Code: "invalid_params", Message: "keep 只能是 local 或 server"}
	}

	ops, _, err := a.db.ListQueue(ctx, 200, 0)
	if err != nil {
		return nil, err
	}
	var target *localdb.Operation
	for index := range ops {
		if ops[index].EntityType == entityType && ops[index].EntityID == entityID && ops[index].State == localdb.StateConflict {
			target = &ops[index]
			break
		}
	}
	if target == nil {
		return map[string]any{"accepted": false, "reason": "conflict_not_found"}, nil
	}

	if keep == "server" {
		if err := a.db.DeleteOperation(ctx, target.ID); err != nil {
			return nil, err
		}
		a.refreshSyncStatus()
		a.logger.Info("sync conflict resolved", "keep", "server", "entityType", entityType, "entityId", entityID)
		return map[string]any{"accepted": true, "keep": "server"}, nil
	}

	if entityType != "task" {
		return map[string]any{"accepted": false, "reason": "unsupported_entity"}, nil
	}
	task, taskErr := a.db.GetLocalTask(ctx, entityID)
	if (taskErr != nil || task.Version == nil) && a.engine != nil {
		// 先拉取一次，拿到服务端最新版本再重定基。
		_ = a.engine.SyncNow(ctx)
		task, taskErr = a.db.GetLocalTask(ctx, entityID)
	}
	if taskErr != nil || task.Version == nil {
		return map[string]any{"accepted": false, "reason": "version_unavailable"}, nil
	}
	if err := a.db.RebaseConflict(ctx, target.ID, *task.Version); err != nil {
		if errors.Is(err, localdb.ErrNotFound) {
			return map[string]any{"accepted": false, "reason": "conflict_not_found"}, nil
		}
		return nil, err
	}
	a.wakeSync()
	a.refreshSyncStatus()
	a.logger.Info("sync conflict resolved", "keep", "local", "entityType", entityType,
		"entityId", entityID, "baseVersion", *task.Version)
	return map[string]any{"accepted": true, "keep": "local", "baseVersion": *task.Version}, nil
}

func (a *App) CloseCapture() {
	if a.capture != nil {
		a.capture.Hide()
	}
}

func (a *App) OpenMain(route string) {
	if strings.TrimSpace(route) == "" {
		route = "/today"
	}
	a.showMain(route)
}

func (a *App) captureLocation() *time.Location {
	timezone := strings.TrimSpace(a.settings.Snapshot().Timezone)
	if timezone != "" {
		if location, err := time.LoadLocation(timezone); err == nil {
			return location
		}
	}
	return time.Local
}

// rememberCapturedTask 写入本地任务投影，并为带具体时间的任务建立提醒投影。
// 只有日期没有时间的任务不进入提醒候选（AC-FR03-09）。
func (a *App) rememberCapturedTask(ctx context.Context, taskID string, payload capture.TaskCreatePayload) {
	priority := strings.TrimSpace(payload.Priority)
	if priority == "" {
		priority = "none"
	}
	dueDate, dueTime := "", ""
	if payload.DueDate != nil {
		dueDate = *payload.DueDate
	}
	if payload.DueTime != nil {
		dueTime = *payload.DueTime
	}
	if err := a.db.UpsertLocalTask(ctx, localdb.LocalTask{
		TaskID:   taskID,
		Title:    payload.Title,
		DueDate:  dueDate,
		DueTime:  dueTime,
		Priority: priority,
		Status:   localdb.ReminderStatusActive,
	}); err != nil {
		a.logger.Warn("save local task failed", "taskId", taskID, "err", err)
	}

	if dueDate == "" || dueTime == "" {
		return
	}
	dueAt, err := time.ParseInLocation("2006-01-02 15:04", dueDate+" "+dueTime, a.captureLocation())
	if err != nil {
		a.logger.Warn("parse captured due time failed", "dueDate", dueDate, "dueTime", dueTime, "err", err)
		return
	}
	if err := a.db.UpsertReminderTask(ctx, localdb.ReminderTask{
		TaskID: taskID,
		Title:  payload.Title,
		DueAt:  dueAt.UTC(),
		Status: localdb.ReminderStatusActive,
	}); err != nil {
		a.logger.Warn("save reminder task failed", "taskId", taskID, "err", err)
	}
}

/* ---------- 系统提醒 ---------- */

type shellNotifier struct {
	app *App
}

func (n *shellNotifier) Available() bool {
	return n.app.shell != nil && n.app.shell.TrayAvailable()
}

func (n *shellNotifier) Notify(title, text, route string) error {
	n.app.notificationMu.Lock()
	n.app.reminderRoute = route
	n.app.notificationMu.Unlock()
	if err := n.app.shell.ShowBalloon(title, text, win32.NIIFInfo); err != nil {
		return err
	}
	n.app.logger.Info("reminder notification shown", "title", title, "text", text, "route", route)
	return nil
}

func (a *App) openNotificationRoute() {
	a.notificationMu.Lock()
	route := a.reminderRoute
	a.notificationMu.Unlock()
	if route == "" {
		route = "/today"
	}
	a.logger.Info("reminder notification clicked", "route", route)
	a.showMain(route)
}

// RemindersState 返回提醒组件状态（本地扩展，D-7 尚未定义）。
func (a *App) RemindersState(ctx context.Context) (map[string]any, error) {
	status := reminder.Status{}
	if a.reminder != nil {
		status = a.reminder.Status()
	}
	missed, err := a.db.MissedReminderCount(ctx, time.Now().UTC().Add(-reminder.MissedWindow))
	if err != nil {
		return nil, err
	}
	next, err := a.db.NextReminderDue(ctx, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	var nextDue any
	if next != nil {
		nextDue = next.UTC().Format(time.RFC3339Nano)
	}
	var lastError any
	if status.LastError != "" {
		lastError = status.LastError
	}
	return map[string]any{
		"available":   status.Available,
		"missedCount": missed,
		"nextDueAt":   nextDue,
		"lastError":   lastError,
	}, nil
}

/* ---------- 开机自启 ---------- */

func (a *App) applyAutostartOnStartup() {
	if os.Getenv("TODO_WINDOWS_SKIP_AUTOSTART") == "1" {
		a.logger.Warn("autostart registry sync skipped by TODO_WINDOWS_SKIP_AUTOSTART")
		return
	}

	exePath, err := os.Executable()
	if err != nil {
		a.setAutostartError(err.Error())
		a.logger.Warn("resolve executable path failed", "err", err)
		return
	}

	settings := a.settings.Snapshot()
	if settings.Autostart {
		if err := autostart.Enable(exePath); err != nil {
			a.setAutostartError(err.Error())
			a.logger.Warn("enable autostart failed", "err", err)
		}
		return
	}
	if err := autostart.Disable(); err != nil {
		a.setAutostartError(err.Error())
		a.logger.Warn("disable autostart failed", "err", err)
	}
}

func (a *App) setAutostartError(message string) {
	a.autostartMu.Lock()
	a.autostartErr = message
	a.autostartMu.Unlock()
}

func (a *App) getAutostartError() string {
	a.autostartMu.Lock()
	defer a.autostartMu.Unlock()
	return a.autostartErr
}

/* ---------- 托盘状态 ---------- */

// emitSyncState 在同步状态变化时向 Web 推送 sync.stateChanged（D-7 §2.5）。
// 首屏就绪前的状态由 AppReady 统一补发，避免事件落在空页面。
func (a *App) emitSyncState() {
	if a.host == nil {
		return
	}
	a.readyMu.Lock()
	ready := a.ready
	a.readyMu.Unlock()
	if !ready {
		return
	}

	state, err := a.SyncState(context.Background())
	if err != nil {
		a.logger.Warn("build sync state failed", "err", err)
		return
	}
	data, err := json.Marshal(state)
	if err != nil {
		return
	}
	a.syncEventMu.Lock()
	if string(data) == a.lastSyncEvent {
		a.syncEventMu.Unlock()
		return
	}
	a.lastSyncEvent = string(data)
	a.syncEventMu.Unlock()

	a.host.Emit("sync.stateChanged", state)
}

func (a *App) refreshSyncStatus() {
	// 只读状态与同步状态均与托盘无关：Web 端即使没有托盘也要收到推送。
	a.syncReadOnlyState()
	a.emitSyncState()
	if a.shell == nil {
		return
	}
	stats, err := a.db.QueueStats(context.Background())
	if err != nil {
		a.logger.Warn("refresh tray status failed", "err", err)
		return
	}

	text := "已同步"
	switch {
	case stats.ByState[localdb.StateConflict] > 0:
		text = "有冲突待处理"
	case stats.ByState[localdb.StateFailed] > 0:
		text = "同步失败"
	case a.authPausedCode() == connection.CodeAccountLocked:
		text = "账号已锁定"
	case a.authPausedCode() == connection.CodeInvalidPassword:
		text = "访问密码错误"
	case a.isOffline():
		text = "离线"
	case stats.Total > 0:
		text = fmt.Sprintf("%d 条待同步", stats.Total)
	}

	a.statusMu.Lock()
	a.statusText = text
	a.statusMu.Unlock()
	a.shell.SetStatus(text)
}

func (a *App) currentStatus() string {
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	if a.statusText != "" {
		return a.statusText
	}
	return "本地骨架"
}

/* ---------- 注入脚本 ---------- */

func buildInjection(hostInfo map[string]any, basePath string) string {
	info, _ := json.Marshal(hostInfo)
	base, _ := json.Marshal(basePath)
	messagesTable, _ := json.Marshal(messages.Table())
	return fmt.Sprintf(`(function () {
  window.__TODO_BASE_PATH__ = %s;
  window.__TODO_HOST_INFO__ = %s;
  window.__TODO_MESSAGES__ = %s;
  var listeners = [];
  var pending = {};
  var seq = 0;

  function request(method, params) {
    return new Promise(function (resolve, reject) {
      var id = ++seq;
      var timer = setTimeout(function () {
        delete pending[id];
        var timeoutError = new Error('客户端响应超时');
        timeoutError.code = 'timeout';
        reject(timeoutError);
      }, 20000);
      pending[id] = { resolve: resolve, reject: reject, timer: timer };
      try {
        window.chrome.webview.postMessage(JSON.stringify({
          id: id,
          type: 'request',
          method: method,
          params: params || {}
        }));
      } catch (error) {
        clearTimeout(timer);
        delete pending[id];
        var bridgeError = new Error('客户端桥不可用');
        bridgeError.code = 'bridge_unavailable';
        reject(bridgeError);
      }
    });
  }

  window.__TODO_HOST__ = {
    getHostInfo: function () { return window.__TODO_HOST_INFO__; },
    subscribe: function (event, handler) {
      if (typeof event === 'function') {
        handler = event;
        event = null;
      }
      if (typeof handler !== 'function') return function () {};
      var entry = { event: event, handler: handler };
      listeners.push(entry);
      return function () {
        var index = listeners.indexOf(entry);
        if (index >= 0) listeners.splice(index, 1);
      };
    },
    request: request,
    call: request
  };

  window.__TODO_HOST_DISPATCH__ = function (raw) {
    var message;
    try {
      message = typeof raw === 'string' ? JSON.parse(raw) : raw;
    } catch (error) {
      return;
    }
    if (!message) return;

    if (message.type === 'event') {
      listeners.slice().forEach(function (entry) {
        if (entry.event && entry.event !== message.event) return;
        try { entry.handler(message); } catch (error) {}
      });
      return;
    }

    var id = message.id;
    if (id === undefined || id === null) return;
    var entry = pending[id];
    if (!entry) return;
    delete pending[id];
    clearTimeout(entry.timer);

    if (message.ok) {
      entry.resolve(message.result);
      return;
    }
    var rpcError = new Error((message.error && message.error.message) || '操作失败');
    rpcError.code = (message.error && message.error.code) || 'unexpected';
    entry.reject(rpcError);
  };

  if (window.chrome && window.chrome.webview && window.chrome.webview.addEventListener) {
    window.chrome.webview.addEventListener('message', function () {
      // WebView2 会把 postMessage 的请求回显一次；请求回显全部忽略。
    });
  }
})();`, string(base), string(info), string(messagesTable))
}
