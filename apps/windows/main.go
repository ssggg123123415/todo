//go:build windows

package main

import (
	"fmt"
	"log"
	"os"
	"syscall"

	"golang.org/x/sys/windows"

	"todo/windows/internal/app"
	"todo/windows/internal/messages"
	"todo/windows/internal/version"
	"todo/windows/internal/win32"
)

func main() {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--version", "-version", "-v":
			// GUI 子系统默认没有控制台；从 cmd/PowerShell 调用时附着父控制台再输出。
			attachConsole := syscall.NewLazyDLL("kernel32.dll").NewProc("AttachConsole")
			_, _, _ = attachConsole.Call(^uintptr(0))
			if handle, err := windows.GetStdHandle(windows.STD_OUTPUT_HANDLE); err == nil {
				os.Stdout = os.NewFile(uintptr(handle), "stdout")
			}
			fmt.Println(version.Version)
			return
		}
	}
	if err := app.Run(); err != nil {
		log.Printf("启动失败: %v", err)
		win32.MessageBox(0, err.Error(), messages.Text(messages.StartupFailTitle), win32.MBOK|win32.MBIconError)
		os.Exit(1)
	}
}
