//go:build windows

// Package singleinstance 使用命名互斥体保证同一会话内只运行一个客户端实例。
package singleinstance

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Lock 持有命名互斥体句柄。
type Lock struct {
	handle windows.Handle
}

// Acquire 创建本地会话命名互斥体。alreadyRunning=true 时第二个实例应转交参数后退出。
func Acquire(name string) (lock *Lock, alreadyRunning bool, err error) {
	if name == "" {
		return nil, false, fmt.Errorf("单实例名称不能为空")
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, false, err
	}

	handle, createErr := windows.CreateMutex(nil, false, namePtr)
	if createErr == windows.ERROR_ALREADY_EXISTS {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return nil, true, nil
	}
	if createErr != nil {
		return nil, false, fmt.Errorf("创建单实例锁失败：%w", createErr)
	}
	return &Lock{handle: handle}, false, nil
}

// Close 释放互斥体。
func (l *Lock) Close() {
	if l == nil || l.handle == 0 {
		return
	}
	_ = windows.CloseHandle(l.handle)
	l.handle = 0
}
