package config

import (
	"log/slog"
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
	if cfg.TelegramServerURL != "http://127.0.0.1:8081" || cfg.HTTPTimeout != 30*time.Second {
		t.Errorf("неожиданные значения: %+v", cfg)
	}
}

func TestLoadValidation(t *testing.T) {
	cases := map[string]string{
		"PQ_LOG_LEVEL":        "verbose",
		"PQ_WORKERS":          "0",
		"PQ_BATCH_DEBOUNCE":   "1ms",
		"PQ_MAX_FILE_SIZE_MB": "abc",
		"PQ_MAX_IMAGE_PIXELS": "1",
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
