package db

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMigrateCreatesFrozenSchema(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test file")
	}
	repoRoot := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..")

	database, err := Open(filepath.Join(t.TempDir(), "todo.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	if err := Migrate(ctx, database, filepath.Join(repoRoot, "db")); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var version int
	if err := database.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != SchemaVersion {
		t.Fatalf("user_version = %d, want %d", version, SchemaVersion)
	}

	var tables int
	if err := database.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
		t.Fatalf("count tables: %v", err)
	}
	if tables != 22 {
		t.Fatalf("table count = %d, want 22", tables)
	}

	var modules int
	if err := database.QueryRowContext(ctx, "SELECT COUNT(*) FROM module_setting").Scan(&modules); err != nil {
		t.Fatalf("count module_setting: %v", err)
	}
	if modules != 3 {
		t.Fatalf("module_setting rows = %d, want 3", modules)
	}

	if err := Migrate(ctx, database, filepath.Join(repoRoot, "db")); err != nil {
		t.Fatalf("second migrate should be a no-op: %v", err)
	}
}
