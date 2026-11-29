package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultsAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	settings := store.Snapshot()
	if !settings.Autostart {
		t.Fatal("autostart should default to true")
	}
	if settings.BasePath != DefaultBasePath || settings.Hotkey != "Ctrl+Alt+Space" || settings.Locale != DefaultLocale {
		t.Fatalf("unexpected defaults: %+v", settings)
	}

	if err := store.SetConnection("http://127.0.0.1:8080/"); err != nil {
		t.Fatalf("SetConnection() error = %v", err)
	}
	if err := store.SetHotkey("ctrl+alt+space"); err != nil {
		t.Fatalf("SetHotkey() error = %v", err)
	}
	if err := store.SetAutostart(false); err != nil {
		t.Fatalf("SetAutostart() error = %v", err)
	}
	if err := store.SetTimezone("Asia/Shanghai"); err != nil {
		t.Fatalf("SetTimezone() error = %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen error = %v", err)
	}
	got := reopened.Snapshot()
	if got.ServerURL != "http://127.0.0.1:8080" {
		t.Fatalf("ServerURL = %q", got.ServerURL)
	}
	if got.Hotkey != "Ctrl+Alt+Space" {
		t.Fatalf("Hotkey = %q", got.Hotkey)
	}
	if got.Autostart {
		t.Fatal("Autostart should be false after save")
	}
	if got.Timezone != "Asia/Shanghai" {
		t.Fatalf("Timezone = %q", got.Timezone)
	}
}

func TestAutostartDefaultsWhenFieldMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte(`{"serverUrl":"http://127.0.0.1:8080"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if !store.Snapshot().Autostart {
		t.Fatal("missing autostart field should default to true")
	}
}

func TestConsumeNoticeOnce(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	consumed, err := store.ConsumeNotice("deeplink_invalid")
	if err != nil || !consumed {
		t.Fatalf("first ConsumeNotice() = %v, %v", consumed, err)
	}
	consumed, err = store.ConsumeNotice("deeplink_invalid")
	if err != nil || consumed {
		t.Fatalf("second ConsumeNotice() = %v, %v", consumed, err)
	}
	if !store.NoticeConsumed("deeplink_invalid") {
		t.Fatal("NoticeConsumed() = false")
	}
}

func TestNormalizeBasePath(t *testing.T) {
	valid := map[string]string{
		"/app":  "/app",
		"/app/": "/app",
		"app":   "/app",
		"/a/b/": "/a/b",
		"":      DefaultBasePath,
	}
	for raw, want := range valid {
		got, err := NormalizeBasePath(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeBasePath(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}

	invalid := []string{"/", "/app/../x", "/app?x=1", "/app#x", "/app\\x", "/app x"}
	for _, raw := range invalid {
		if _, err := NormalizeBasePath(raw); err == nil {
			t.Fatalf("NormalizeBasePath(%q) expected error", raw)
		}
	}
}

func TestCorruptSettingsFallback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dir)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	if len(store.Snapshot().ConsumedNotices) != 0 {
		t.Fatalf("unexpected notices: %+v", store.Snapshot().ConsumedNotices)
	}
	if _, err := os.Stat(path + ".bad"); err != nil {
		t.Fatalf("corrupt settings backup missing: %v", err)
	}
}
