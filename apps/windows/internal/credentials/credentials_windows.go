//go:build windows

// Package credentials 使用 Windows DPAPI 保存服务访问密码（PRD FR-06 系统凭据保护）。
package credentials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileName               = "credential.bin"
	deviceTokenFileName    = "device_session.bin"
	cryptProtectUIForbid   = 0x1
	credentialDescription  = "personal-todo-windows-credential"
	deviceTokenDescription = "personal-todo-windows-device-session"
)

// ErrNotFound 表示尚未保存密码。
var ErrNotFound = errors.New("尚未保存访问密码")

type dataBlob struct {
	cbData uint32
	pbData *byte
}

var (
	crypt32                = windows.NewLazySystemDLL("crypt32.dll")
	kernel32               = windows.NewLazySystemDLL("kernel32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	procLocalFree          = kernel32.NewProc("LocalFree")
)

// Save 使用当前 Windows 用户上下文的 DPAPI 加密保存密码。
func Save(dir, password string) error {
	if password == "" {
		return Delete(dir)
	}
	return saveFile(dir, fileName, password, credentialDescription)
}

// Load 读取并解密密码；未保存时返回 ErrNotFound。
func Load(dir string) (string, error) {
	return loadFile(dir, fileName)
}

// Delete 删除已保存的密码。
func Delete(dir string) error {
	return deleteFile(dir, fileName)
}

// SaveDeviceToken 保存设备会话令牌；令牌绑定到设备后必须复用，否则无法再次绑定。
func SaveDeviceToken(dir, token string) error {
	if token == "" {
		return DeleteDeviceToken(dir)
	}
	return saveFile(dir, deviceTokenFileName, token, deviceTokenDescription)
}

// LoadDeviceToken 读取设备会话令牌；未保存时返回 ErrNotFound。
func LoadDeviceToken(dir string) (string, error) {
	return loadFile(dir, deviceTokenFileName)
}

// DeleteDeviceToken 删除设备会话令牌（401 或重新连接时）。
func DeleteDeviceToken(dir string) error {
	return deleteFile(dir, deviceTokenFileName)
}

func saveFile(dir, name, plain, description string) error {
	encrypted, err := protect([]byte(plain), description)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建凭据目录失败：%w", err)
	}
	target := filepath.Join(dir, name)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, encrypted, 0o600); err != nil {
		return fmt.Errorf("写入凭据失败：%w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换凭据文件失败：%w", err)
	}
	return nil
}

func loadFile(dir, name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("读取凭据失败：%w", err)
	}
	plain, err := unprotect(data)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func deleteFile(dir, name string) error {
	err := os.Remove(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("删除凭据失败：%w", err)
	}
	return nil
}

// Exists 报告是否已保存密码。
func Exists(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, fileName))
	return err == nil
}

func protect(plain []byte, descriptionText string) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("密码不能为空")
	}
	in := dataBlob{cbData: uint32(len(plain)), pbData: &plain[0]}
	description, _ := windows.UTF16PtrFromString(descriptionText)

	var out dataBlob
	ok, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)),
		uintptr(unsafe.Pointer(description)),
		0,
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	if ok == 0 {
		return nil, fmt.Errorf("DPAPI 加密失败：%w", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	if out.cbData == 0 || out.pbData == nil {
		return nil, errors.New("DPAPI 加密返回空数据")
	}
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}

func unprotect(encrypted []byte) ([]byte, error) {
	if len(encrypted) == 0 {
		return nil, errors.New("凭据文件为空")
	}
	in := dataBlob{cbData: uint32(len(encrypted)), pbData: &encrypted[0]}

	var out dataBlob
	ok, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		cryptProtectUIForbid,
		uintptr(unsafe.Pointer(&out)),
	)
	if ok == 0 {
		return nil, fmt.Errorf("DPAPI 解密失败：%w", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	if out.cbData == 0 || out.pbData == nil {
		return nil, errors.New("DPAPI 解密返回空数据")
	}
	result := make([]byte, out.cbData)
	copy(result, unsafe.Slice(out.pbData, out.cbData))
	return result, nil
}
