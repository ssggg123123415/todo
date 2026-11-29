package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Config 是服务启动配置，全部来自环境变量；缺省值面向在 services/api 目录执行 go run。
type Config struct {
	ListenAddr          string
	DBPath              string
	MigrationsDir       string
	OpenAPIPath         string
	GlobalRatePerMinute int
	MaxBodyBytes        int64
}

func Load() (Config, error) {
	cfg := Config{
		ListenAddr:    envString("TODO_LISTEN_ADDR", "127.0.0.1:8080"),
		DBPath:        envString("TODO_DB_PATH", filepath.Join("data", "todo.db")),
		MigrationsDir: envString("TODO_MIGRATIONS_DIR", filepath.Join("..", "..", "db")),
		OpenAPIPath:   envString("TODO_OPENAPI_PATH", filepath.Join("..", "..", "openapi", "openapi.yaml")),
	}

	rate, err := envInt("TODO_RATE_LIMIT_PER_MINUTE", 300)
	if err != nil {
		return Config{}, err
	}
	if rate <= 0 {
		return Config{}, fmt.Errorf("TODO_RATE_LIMIT_PER_MINUTE must be positive")
	}
	cfg.GlobalRatePerMinute = rate

	maxBody, err := envInt64("TODO_MAX_BODY_BYTES", 1<<20)
	if err != nil {
		return Config{}, err
	}
	if maxBody <= 0 {
		return Config{}, fmt.Errorf("TODO_MAX_BODY_BYTES must be positive")
	}
	cfg.MaxBodyBytes = maxBody

	return cfg, nil
}

func envString(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s is not an integer: %w", key, err)
	}
	return value, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s is not an integer: %w", key, err)
	}
	return value, nil
}
