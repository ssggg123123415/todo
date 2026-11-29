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
