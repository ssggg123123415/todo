// Package messages 提供壳层原生文案表（D-7 v1.1 §2.1、§2.8）。
// 文案集中在此，壳层代码不得硬编码中文；注入 Web 的 __TODO_MESSAGES__ 与本表同源。
package messages

import "fmt"

// Key 是文案键名。
type Key string

const (
	TrayStatus        Key = "tray.status"
	TrayOpen          Key = "tray.open"
	TrayCapture       Key = "tray.capture"
	TrayAutostart     Key = "tray.autostart"
	TraySettings      Key = "tray.settings"
	TrayQuit          Key = "tray.quit"
	TrayTooltip       Key = "tray.tooltip"
	HotkeyConflict    Key = "hotkey.conflict"
	AutostartOnTitle  Key = "tray.autostart.on.title"
	AutostartOnText   Key = "tray.autostart.on.text"
	AutostartOffTitle Key = "tray.autostart.off.title"
	AutostartOffText  Key = "tray.autostart.off.text"
	AutostartFail     Key = "tray.autostart.fail.title"
	MinimizedTitle    Key = "tray.minimized.title"
	MinimizedText     Key = "tray.minimized.text"
	QuitTitle         Key = "quit.title"
	QuitText          Key = "quit.text"
	AppTitle          Key = "app.title"
	CaptureTitle      Key = "capture.title"
	StartupFailTitle  Key = "startup.fail.title"
	ReminderDueTitle  Key = "reminder.due.title"
	ReminderDueText   Key = "reminder.due.text"
	ReminderGroup     Key = "reminder.group.title"
	ReminderMissed    Key = "reminder.missed.title"
	ReminderMissedTxt Key = "reminder.missed.text"
	ReminderNone      Key = "reminder.none"
)

var zh = map[Key]string{
	TrayStatus:        "状态：%s",
	TrayOpen:          "打开主窗口",
	TrayCapture:       "快速捕获",
	TrayAutostart:     "开机自启",
	TraySettings:      "连接设置",
	TrayQuit:          "退出",
	TrayTooltip:       "个人事务中枢 - %s",
	HotkeyConflict:    "快捷键注册失败：%s",
	AutostartOnTitle:  "开机自启",
	AutostartOnText:   "已开启开机自启。",
	AutostartOffTitle: "开机自启",
	AutostartOffText:  "已关闭开机自启，提醒将依赖手动启动客户端。",
	AutostartFail:     "开机自启设置失败",
	MinimizedTitle:    "已最小化到托盘",
	MinimizedText:     "客户端仍在后台运行；可从托盘菜单退出。",
	QuitTitle:         "确认退出",
	QuitText:          "存在 %d 条待同步操作，退出后不会自动同步。仍要退出吗？",
	AppTitle:          "个人事务中枢",
	CaptureTitle:      "快速捕获",
	StartupFailTitle:  "个人事务中枢启动失败",
	ReminderDueTitle:  "任务到期",
	ReminderDueText:   "%s",
	ReminderGroup:     "%d 个任务到期",
	ReminderMissed:    "%d 个错过的任务",
	ReminderMissedTxt: "最近 7 天到期但未提醒，点击查看今日。",
	ReminderNone:      "没有即将到期的任务",
}

var en = map[Key]string{
	TrayStatus:        "Status: %s",
	TrayOpen:          "Open main window",
	TrayCapture:       "Quick capture",
	TrayAutostart:     "Start with Windows",
	TraySettings:      "Connection settings",
	TrayQuit:          "Quit",
	TrayTooltip:       "Todo Hub - %s",
	HotkeyConflict:    "Hotkey registration failed: %s",
	AutostartOnTitle:  "Start with Windows",
	AutostartOnText:   "Start with Windows enabled.",
	AutostartOffTitle: "Start with Windows",
	AutostartOffText:  "Start with Windows disabled; reminders require manual launch.",
	AutostartFail:     "Failed to update start with Windows",
	MinimizedTitle:    "Minimized to tray",
	MinimizedText:     "The client is still running in the background; quit from the tray menu.",
	QuitTitle:         "Confirm quit",
	QuitText:          "%d pending operations will not sync after quitting. Quit anyway?",
	AppTitle:          "Todo Hub",
	CaptureTitle:      "Quick capture",
	StartupFailTitle:  "Todo Hub failed to start",
	ReminderDueTitle:  "Task due",
	ReminderDueText:   "%s",
	ReminderGroup:     "%d tasks due",
	ReminderMissed:    "%d missed tasks",
	ReminderMissedTxt: "Due in the last 7 days without a reminder. Click to open Today.",
	ReminderNone:      "No upcoming tasks",
}

// Text 返回格式化后的文案；缺失键使用英文兜底，再缺失则返回键名。
func Text(key Key, args ...any) string {
	template, ok := zh[key]
	if !ok {
		template, ok = en[key]
	}
	if !ok {
		template = string(key)
	}
	if len(args) == 0 {
		return template
	}
	return fmt.Sprintf(template, args...)
}

// Table 返回可注入 Web 的文案快照。
func Table() map[string]string {
	table := make(map[string]string, len(zh))
	for key, value := range zh {
		table[string(key)] = value
	}
	return table
}
