package authguard

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testURL = "http://127.0.0.1:18081/api"

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newGuardAt(t *testing.T, store Store, version func() string, now *time.Time) *Guard {
	t.Helper()
	guard := New(discardLogger(), store, version)
	guard.now = func() time.Time { return *now }
	return guard
}

func fixedVersion(version string) func() string {
	return func() string { return version }
}

func TestInvalidPasswordPausesUntilCredentialChanges(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	version := "cred-v1"
	guard := newGuardAt(t, nil, func() string { return version }, &now)

	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() before failure = %+v, want nil", pause)
	}

	guard.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)

	pause := guard.Check(testURL, "sync.login")
	if pause == nil || pause.Code != CodeInvalidPassword {
		t.Fatalf("Check() for paused credential = %+v, want invalid_password", pause)
	}
	if pause.RetryAfter(now) != 0 {
		t.Fatalf("invalid_password should not advertise a retry time, got %d", pause.RetryAfter(now))
	}

	// 凭据版本变化即视为恢复尝试，不受旧暂停影响。
	version = "cred-v2"
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after credential change = %+v, want nil", pause)
	}
	// 服务地址变化同样视为不同目标。
	guard.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)
	if pause := guard.Check("http://127.0.0.1:18082/api", "sync.login"); pause != nil {
		t.Fatalf("Check() for other server = %+v, want nil", pause)
	}
}

func TestAccountLockedPauseExpiresAtRetryTime(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.login", CodeAccountLocked, "连续登录失败次数过多，请稍后再试", 60)
	pause := guard.Check(testURL, "sync.login")
	if pause == nil || pause.Code != CodeAccountLocked {
		t.Fatalf("Check() = %+v, want account_locked", pause)
	}
	if got := pause.RetryAfter(now); got != 60 {
		t.Fatalf("RetryAfter() = %d, want 60", got)
	}
	if want := now.Add(60 * time.Second); !pause.Until.Equal(want) {
		t.Fatalf("Until = %v, want %v", pause.Until, want)
	}

	now = now.Add(59 * time.Second)
	if pause := guard.Check(testURL, "sync.login"); pause == nil {
		t.Fatalf("Check() still inside lock window should be paused")
	}
	now = now.Add(2 * time.Second)
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after retry time = %+v, want nil", pause)
	}
}

func TestAccountLockedWithoutRetryAfterUsesFifteenMinutes(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.refresh", CodeAccountLocked, "连续登录失败次数过多，请稍后再试", 0)
	pause := guard.Check(testURL, "sync.refresh")
	if pause == nil {
		t.Fatalf("Check() = nil, want account_locked pause")
	}
	if want := now.Add(DefaultLockedWait); !pause.Until.Equal(want) {
		t.Fatalf("Until = %v, want %v", pause.Until, want)
	}
}

func TestRepeatedLockedResponseKeepsOriginalRetryTime(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.login", CodeAccountLocked, "locked", 0)
	original := guard.Pause(testURL).Until

	now = now.Add(5 * time.Minute)
	guard.Failed(testURL, "settings.test", CodeAccountLocked, "locked", 0)

	pause := guard.Pause(testURL)
	if pause == nil || !pause.Until.Equal(original) {
		t.Fatalf("Until = %v, want unchanged %v", pause, original)
	}
	if pause.Source != "settings.test" {
		t.Fatalf("Source = %q, want settings.test", pause.Source)
	}
}

func TestSucceededOnlyClearsMatchingServer(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)
	guard.Succeeded("http://127.0.0.1:18082/api", "settings.test")
	if pause := guard.Check(testURL, "sync.login"); pause == nil {
		t.Fatalf("other server success must not clear the pause")
	}

	guard.Succeeded(testURL, "sync.login")
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after success = %+v, want nil", pause)
	}
}

func TestClearUnblocksExplicitRetry(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)
	guard.Clear("user.retry")
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after Clear = %+v, want nil", pause)
	}
}

func TestFailedIgnoresNonAuthCodes(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	guard := newGuardAt(t, nil, fixedVersion("cred-v1"), &now)

	guard.Failed(testURL, "sync.login", "unreachable", "无法连接", 0)
	guard.Failed(testURL, "sync.login", "server_error", "服务端错误", 0)
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("network failures must not pause authentication, got %+v", pause)
	}
}

// TestClearUninitializedOnlyDropsInvalidPassword 覆盖 GAP-06：未初始化的纠正只解除
// invalid_password 误判，账号锁定等真实暂停保持不变。
func TestClearUninitializedOnlyDropsInvalidPassword(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "auth-pause.json")
	store := NewFileStore(path)

	guard := newGuardAt(t, store, fixedVersion("cred-v1"), &now)
	guard.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)
	guard.ClearUninitialized("server.initialized")
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after ClearUninitialized = %+v, want nil", pause)
	}
	if record, err := store.Load(); err != nil || record.Code != "" {
		t.Fatalf("cleared pause record should be removed, got %+v (err %v)", record, err)
	}

	guard.Failed(testURL, "sync.login", CodeAccountLocked, "连续登录失败次数过多，请稍后再试", 60)
	guard.ClearUninitialized("server.initialized")
	pause := guard.Check(testURL, "sync.login")
	if pause == nil || pause.Code != CodeAccountLocked {
		t.Fatalf("account_locked must survive ClearUninitialized, got %+v", pause)
	}
}

// TestClearUninitializedWithoutPauseIsNoop 保证无暂停时不会写入任何记录。
func TestClearUninitializedWithoutPauseIsNoop(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "auth-pause.json")
	store := NewFileStore(path)

	guard := newGuardAt(t, store, fixedVersion("cred-v1"), &now)
	guard.ClearUninitialized("server.initialized")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no pause record should be created, stat err = %v", err)
	}
	if pause := guard.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() = %+v, want nil", pause)
	}
}

// TestInvalidPasswordPauseSurvivesRestart 模拟“错误凭据首次失败 → 退出 → 重启”。
func TestInvalidPasswordPauseSurvivesRestart(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "auth-pause.json")
	store := NewFileStore(path)

	first := newGuardAt(t, store, fixedVersion("cred-v1"), &now)
	first.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)
	if pause := first.Check(testURL, "sync.login"); pause == nil {
		t.Fatalf("first process should be paused")
	}

	// 同一凭据版本重启后仍暂停，不再自动登录。
	second := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v1"), &now)
	pause := second.Check(testURL, "sync.login")
	if pause == nil || pause.Code != CodeInvalidPassword {
		t.Fatalf("Check() after restart = %+v, want invalid_password", pause)
	}
	if !pause.Since.Equal(now) {
		t.Fatalf("Since = %v, want %v", pause.Since, now)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	record := string(data)
	if !strings.Contains(record, `"credentialVersion": "cred-v1"`) {
		t.Fatalf("pause record should reference the credential version: %s", record)
	}
	for _, forbidden := range []string{"\"password\":", "sha256", "digest", "fingerprint"} {
		if strings.Contains(strings.ToLower(record), forbidden) {
			t.Fatalf("pause record must not contain %q: %s", forbidden, record)
		}
	}
}

// TestAccountLockedPauseSurvivesRestartUntilRetryTime 模拟“锁定期间重启”。
func TestAccountLockedPauseSurvivesRestartUntilRetryTime(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "auth-pause.json")

	first := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v1"), &now)
	first.Failed(testURL, "sync.login", CodeAccountLocked, "连续登录失败次数过多，请稍后再试", 60)
	wantUntil := now.Add(60 * time.Second)

	now = now.Add(30 * time.Second)
	second := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v1"), &now)
	pause := second.Check(testURL, "sync.login")
	if pause == nil || pause.Code != CodeAccountLocked {
		t.Fatalf("Check() after restart = %+v, want account_locked", pause)
	}
	if !pause.Until.Equal(wantUntil) {
		t.Fatalf("Until = %v, want %v (must keep the original retry time)", pause.Until, wantUntil)
	}
	if got := pause.RetryAfter(now); got != 30 {
		t.Fatalf("RetryAfter() = %d, want 30", got)
	}

	// 解除时间已过：重启后正常尝试，不再命中暂停。
	now = now.Add(31 * time.Second)
	third := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v1"), &now)
	if pause := third.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() after retry time = %+v, want nil", pause)
	}
	if record, err := NewFileStore(path).Load(); err != nil || record.Code != "" {
		t.Fatalf("expired pause record should be cleared, got %+v (err %v)", record, err)
	}
}

// TestRestartWithNewCredentialVersionClearsPause 覆盖“换凭据仍要清除”。
func TestRestartWithNewCredentialVersionClearsPause(t *testing.T) {
	now := time.Date(2026, 12, 17, 23, 40, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "auth-pause.json")

	first := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v1"), &now)
	first.Failed(testURL, "sync.login", CodeInvalidPassword, "访问密码错误", 0)

	second := newGuardAt(t, NewFileStore(path), fixedVersion("cred-v2"), &now)
	if pause := second.Check(testURL, "sync.login"); pause != nil {
		t.Fatalf("Check() with new credential version = %+v, want nil", pause)
	}
	if record, err := NewFileStore(path).Load(); err != nil || record.Code != "" {
		t.Fatalf("stale pause record should be cleared, got %+v (err %v)", record, err)
	}
}
