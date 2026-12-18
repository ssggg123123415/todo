//go:build windows

package credentials

import (
	"errors"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if Exists(dir) {
		t.Fatal("Exists() = true on empty dir")
	}
	if _, err := Load(dir); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load() error = %v, want ErrNotFound", err)
	}

	const password = "correct horse battery"
	if err := Save(dir, password); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if !Exists(dir) {
		t.Fatal("Exists() = false after Save")
	}
	got, err := Load(dir)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got != password {
		t.Fatalf("Load() = %q, want %q", got, password)
	}

	if err := Delete(dir); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if Exists(dir) {
		t.Fatal("Exists() = true after Delete")
	}
}

func TestVersionRotatesOnEverySave(t *testing.T) {
	dir := t.TempDir()

	if err := Save(dir, "first-password"); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	first := Version(dir)
	if len(first) != 36 {
		t.Fatalf("Version() = %q, want UUID length", first)
	}
	if again := Version(dir); again != first {
		t.Fatalf("Version() changed without Save: %q -> %q", first, again)
	}

	// 即使保存相同密码，用户明确更新凭据也应轮换版本，使旧暂停失效。
	if err := Save(dir, "first-password"); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	if second := Version(dir); second == first {
		t.Fatalf("Version() = %q after Save, want a new random identifier", second)
	}

	if err := Delete(dir); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if after := Version(dir); after == first {
		t.Fatalf("Version() after Delete = %q, want regenerated identifier", after)
	}
}
