package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("BOT_TOKEN", "123:abc")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.BotToken != "123:abc" {
		t.Errorf("BotToken = %q", cfg.BotToken)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.Workers != DefaultWorkers() {
		t.Errorf("Workers = %d, want %d", cfg.Workers, DefaultWorkers())
	}
	if cfg.BatchDebounce != 700*time.Millisecond {
		t.Errorf("BatchDebounce = %s", cfg.BatchDebounce)
	}
	if cfg.MaxFileSizeBytes != 20<<20 {
		t.Errorf("MaxFileSizeBytes = %d", cfg.MaxFileSizeBytes)
	}
	if cfg.ProfilesFile != "data/profiles.json" {
		t.Errorf("ProfilesFile = %q", cfg.ProfilesFile)
	}
	if cfg.MongoURI != "" || cfg.MongoDB != "photoqualy" || cfg.MongoTimeout != 10*time.Second {
		t.Errorf("неожиданные настройки MongoDB: uri=%q db=%q timeout=%s", cfg.MongoURI, cfg.MongoDB, cfg.MongoTimeout)
	}
	if cfg.HTTPTimeout != 5*time.Minute {
		t.Errorf("HTTPTimeout = %s", cfg.HTTPTimeout)
	}
}

func TestLoadRequiresToken(t *testing.T) {
	t.Setenv("BOT_TOKEN", "   ")
	if _, err := Load(); err == nil {
		t.Fatal("Load() ожидает ошибку без BOT_TOKEN")
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("BOT_TOKEN", "123:abc")
	t.Setenv("PQ_LOG_LEVEL", "DEBUG")
	t.Setenv("PQ_WORKERS", "3")
	t.Setenv("PQ_BATCH_DEBOUNCE", "1500ms")
	t.Setenv("PQ_MAX_FILES_PER_BATCH", "5")
	t.Setenv("PQ_MAX_FILE_SIZE_MB", "10")
	t.Setenv("PQ_MAX_IMAGE_PIXELS", "5000000")
	t.Setenv("PQ_PROFILES_FILE", "tmp/profiles.json")
	t.Setenv("PQ_MONGO_URI", "mongodb://user:pass@localhost:27017/?authSource=admin")
	t.Setenv("PQ_MONGO_DB", "photoqualy_test")
	t.Setenv("PQ_MONGO_TIMEOUT", "25s")
	t.Setenv("PQ_TELEGRAM_API_URL", "http://127.0.0.1:8081/")
	t.Setenv("PQ_HTTP_TIMEOUT", "30s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.LogLevel != slog.LevelDebug || cfg.Workers != 3 || cfg.MaxFilesPerBatch != 5 {
		t.Errorf("неожиданные значения: %+v", cfg)
	}
	if cfg.BatchDebounce != 1500*time.Millisecond || cfg.MaxFileSizeBytes != 10<<20 {
		t.Errorf("неожиданные значения: %+v", cfg)
	}
	if cfg.MaxImagePixels != 5_000_000 || cfg.ProfilesFile != "tmp/profiles.json" {
		t.Errorf("неожиданные значения: %+v", cfg)
	}
	if cfg.MongoURI != "mongodb://user:pass@localhost:27017/?authSource=admin" ||
		cfg.MongoDB != "photoqualy_test" || cfg.MongoTimeout != 25*time.Second {
		t.Errorf("неожиданные настройки MongoDB: uri=%q db=%q timeout=%s", cfg.MongoURI, cfg.MongoDB, cfg.MongoTimeout)
	}
	if cfg.TelegramServerURL != "http://127.0.0.1:8081" || cfg.HTTPTimeout != 30*time.Second {
		t.Errorf("неожиданные значения: %+v", cfg)
	}
}

func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	old, had := os.LookupEnv(key)
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("Unsetenv(%s): %v", key, err)
	}
	t.Cleanup(func() {
		if had {
			_ = os.Setenv(key, old)
		} else {
			_ = os.Unsetenv(key)
		}
	})
}

func TestLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	const (
		keyA = "PQ_TEST_DOTENV_A"
		keyB = "PQ_TEST_DOTENV_B"
		keyC = "PQ_TEST_DOTENV_C"
		keyD = "PQ_TEST_DOTENV_D"
	)
	unsetEnvForTest(t, keyA)
	unsetEnvForTest(t, keyB)
	unsetEnvForTest(t, keyC)
	t.Setenv(keyD, "from-env")

	content := strings.Join([]string{
		"\ufeff# комментарий",
		"",
		keyA + "=123:abc",
		"export " + keyB + " = \"hello world\"",
		keyC + "='single quoted'",
		keyD + "=from-file",
		"",
	}, "\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadDotEnv(path); err != nil {
		t.Fatalf("LoadDotEnv: %v", err)
	}
	if got := os.Getenv(keyA); got != "123:abc" {
		t.Errorf("%s = %q, want 123:abc", keyA, got)
	}
	if got := os.Getenv(keyB); got != "hello world" {
		t.Errorf("%s = %q, want hello world", keyB, got)
	}
	if got := os.Getenv(keyC); got != "single quoted" {
		t.Errorf("%s = %q, want single quoted", keyC, got)
	}
	if got := os.Getenv(keyD); got != "from-env" {
		t.Errorf("%s = %q: существующая переменная окружения перезаписана", keyD, got)
	}
}

func TestLoadDotEnvMissingFileIsOK(t *testing.T) {
	if err := LoadDotEnv(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatalf("отсутствующий .env не должен быть ошибкой: %v", err)
	}
}

func TestLoadDotEnvMalformed(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"без равно":   "BOT_TOKEN\n",
		"пустой ключ": "=value\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".env")
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := LoadDotEnv(path); err == nil {
				t.Errorf("ожидалась ошибка для %q", content)
			}
		})
	}
}

func TestLoadValidation(t *testing.T) {
	cases := map[string]string{
		"PQ_LOG_LEVEL":        "verbose",
		"PQ_WORKERS":          "0",
		"PQ_BATCH_DEBOUNCE":   "1ms",
		"PQ_MAX_FILE_SIZE_MB": "abc",
		"PQ_MAX_IMAGE_PIXELS": "1",
		"PQ_MONGO_URI":        "http://localhost:27017",
		"PQ_MONGO_TIMEOUT":    "100ms",
		"PQ_HTTP_TIMEOUT":     "999h",
	}
	for key, value := range cases {
		t.Run(key, func(t *testing.T) {
			t.Setenv("BOT_TOKEN", "123:abc")
			t.Setenv(key, value)
			if _, err := Load(); err == nil {
				t.Fatalf("Load() ожидает ошибку для %s=%q", key, value)
			}
		})
	}
}
