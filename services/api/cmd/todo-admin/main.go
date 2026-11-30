// todo-admin 是服务所在机器的本机运维命令，不监听端口、不提供 HTTP。
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"todo/api/internal/auth"
	"todo/api/internal/config"
	"todo/api/internal/db"
	"todo/api/internal/store"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		return fail(1, "INVALID_ARGUMENT", "usage: todo-admin <unbind-device --force [--yes] | reset-password [--password-stdin]>")
	}
	switch args[0] {
	case "unbind-device":
		return runUnbindDevice(args[1:])
	case "reset-password":
		return runResetPassword(args[1:])
	default:
		return fail(1, "INVALID_ARGUMENT", "unknown command: "+args[0])
	}
}

func runResetPassword(args []string) int {
	flags := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	passwordStdin := flags.Bool("password-stdin", false, "read the new password from stdin")
	if err := flags.Parse(args); err != nil {
		return fail(1, "INVALID_ARGUMENT", err.Error())
	}
	if flags.NArg() > 0 {
		return fail(1, "INVALID_ARGUMENT", "password must not be passed as an argument; use --password-stdin")
	}

	var password string
	if *passwordStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fail(1, "INVALID_ARGUMENT", "read password from stdin: "+err.Error())
		}
		password = strings.TrimRight(string(data), "\r\n")
	} else {
		if !interactive() {
			return fail(1, "INVALID_ARGUMENT", "interactive terminal required; use --password-stdin")
		}
		reader := bufio.NewReader(os.Stdin)
		fmt.Fprint(os.Stderr, "输入新密码: ")
		first, err := readPasswordLine(reader)
		if err != nil {
			return fail(1, "INVALID_ARGUMENT", "read password: "+err.Error())
		}
		fmt.Fprint(os.Stderr, "再次输入新密码: ")
		second, err := readPasswordLine(reader)
		if err != nil {
			return fail(1, "INVALID_ARGUMENT", "read password: "+err.Error())
		}
		if first != second {
			return fail(1, "PASSWORD_MISMATCH", "passwords do not match")
		}
		password = first
	}
	if err := auth.ValidatePasswordLength(password); err != nil {
		return fail(1, "VALIDATION_ERROR", err.Error())
	}

	cfg, err := config.Load()
	if err != nil {
		return fail(1, "INVALID_ARGUMENT", err.Error())
	}
	if _, err := os.Stat(cfg.DBPath); errors.Is(err, os.ErrNotExist) {
		return fail(2, "NOT_INITIALIZED", "database not found: "+cfg.DBPath)
	}
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return fail(3, "STORAGE_ERROR", err.Error())
	}
	defer database.Close()

	st := store.New(database)
	ctx := context.Background()
	if _, err := st.Owner(ctx); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fail(2, "NOT_INITIALIZED", "owner is not initialized")
		}
		return fail(3, "STORAGE_ERROR", err.Error())
	}

	passwordHash, passwordAlgo, err := auth.HashPassword(password)
	if err != nil {
		return fail(3, "STORAGE_ERROR", err.Error())
	}
	now := time.Now().UTC()
	revoked, err := st.ResetPassword(ctx, passwordHash, passwordAlgo, now)
	if errors.Is(err, store.ErrNotFound) {
		return fail(2, "NOT_INITIALIZED", "owner is not initialized")
	}
	if err != nil {
		return fail(3, "STORAGE_ERROR", err.Error())
	}
	writeJSON(map[string]any{
		"ok":              true,
		"action":          "reset-password",
		"sessionsRevoked": revoked,
		"at":              now.Format(time.RFC3339),
	})
	return 0
}

func readPasswordLine(reader *bufio.Reader) (string, error) {
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if errors.Is(err, io.EOF) && line == "" {
		return "", io.ErrUnexpectedEOF
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func runUnbindDevice(args []string) int {
	flags := flag.NewFlagSet("unbind-device", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	force := flags.Bool("force", false, "force unbind the current device")
	yes := flags.Bool("yes", false, "skip interactive confirmation")
	if err := flags.Parse(args); err != nil {
		return fail(1, "INVALID_ARGUMENT", err.Error())
	}
	if !*force {
		return fail(1, "INVALID_ARGUMENT", "--force is required")
	}
	if !*yes {
		if !interactive() {
			return fail(1, "CONFIRMATION_REQUIRED", "--yes is required in non-interactive mode")
		}
		fmt.Fprint(os.Stderr, "强制解绑当前设备并吊销其会话，未同步数据视为放弃。输入 yes 继续: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "yes" {
			return fail(1, "CANCELLED", "operation cancelled")
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return fail(1, "INVALID_ARGUMENT", err.Error())
	}
	if _, err := os.Stat(cfg.DBPath); errors.Is(err, os.ErrNotExist) {
		return fail(2, "NOT_INITIALIZED", "database not found: "+cfg.DBPath)
	}
	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return fail(3, "STORAGE_ERROR", err.Error())
	}
	defer database.Close()

	st := store.New(database)
	ctx := context.Background()
	if _, err := st.Owner(ctx); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fail(2, "NOT_INITIALIZED", "owner is not initialized")
		}
		return fail(3, "STORAGE_ERROR", err.Error())
	}

	now := time.Now().UTC()
	revoked, err := st.ForceUnbind(ctx, now)
	if err != nil {
		return fail(3, "STORAGE_ERROR", err.Error())
	}
	writeJSON(map[string]any{
		"ok":              true,
		"action":          "unbind-device",
		"sessionsRevoked": revoked,
		"at":              now.Format(time.RFC3339),
	})
	return 0
}

func interactive() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func fail(exitCode int, code, message string) int {
	writeJSON(map[string]any{"ok": false, "code": code, "message": message})
	return exitCode
}

func writeJSON(value any) {
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}
