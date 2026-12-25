// Package config загружает конфигурацию приложения из переменных окружения
// (и файла .env, если он передан в LoadDotEnv).
package config

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config — все настройки запуска бота.
type Config struct {
	BotToken          string
	LogLevel          slog.Level
	Workers           int
	BatchDebounce     time.Duration
	MaxFilesPerBatch  int
	MaxFileSizeBytes  int64
	MaxImagePixels    int
	ProfilesFile      string
	MongoURI          string
	MongoDB           string
	MongoTimeout      time.Duration
	TelegramServerURL string
	HTTPTimeout       time.Duration
}

const (
	maxTelegramAlbumSize = 10
	maxDownloadSizeMB    = 20 // облачный Bot API не отдаёт файлы больше 20 МБ
)

// Load читает переменные окружения и возвращает проверенную конфигурацию.
func Load() (Config, error) {
	cfg := Config{
		BotToken:    strings.TrimSpace(os.Getenv("BOT_TOKEN")),
		HTTPTimeout: 5 * time.Minute,
	}
	if cfg.BotToken == "" {
		return Config{}, fmt.Errorf("переменная окружения BOT_TOKEN не задана")
	}

	var err error
	if cfg.LogLevel, err = parseLevel(env("PQ_LOG_LEVEL", "info")); err != nil {
		return Config{}, err
	}
	if cfg.Workers, err = envInt("PQ_WORKERS", DefaultWorkers(), 1, 64); err != nil {
		return Config{}, err
	}
	if cfg.BatchDebounce, err = envDuration("PQ_BATCH_DEBOUNCE", 700*time.Millisecond, 50*time.Millisecond, 10*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.MaxFilesPerBatch, err = envInt("PQ_MAX_FILES_PER_BATCH", maxTelegramAlbumSize, 1, 100); err != nil {
		return Config{}, err
	}
	sizeMB, err := envInt("PQ_MAX_FILE_SIZE_MB", maxDownloadSizeMB, 1, 2000)
	if err != nil {
		return Config{}, err
	}
	cfg.MaxFileSizeBytes = int64(sizeMB) << 20
	if cfg.MaxImagePixels, err = envInt("PQ_MAX_IMAGE_PIXELS", 30_000_000, 10_000, 200_000_000); err != nil {
		return Config{}, err
	}
	cfg.ProfilesFile = env("PQ_PROFILES_FILE", "data/profiles.json")
	cfg.MongoURI = strings.TrimSpace(os.Getenv("PQ_MONGO_URI"))
	if cfg.MongoURI != "" &&
		!strings.HasPrefix(cfg.MongoURI, "mongodb://") &&
		!strings.HasPrefix(cfg.MongoURI, "mongodb+srv://") {
		return Config{}, fmt.Errorf("PQ_MONGO_URI: ожидается строка подключения mongodb:// или mongodb+srv://")
	}
	cfg.MongoDB = env("PQ_MONGO_DB", "photoqualy")
	if cfg.MongoTimeout, err = envDuration("PQ_MONGO_TIMEOUT", 10*time.Second, time.Second, 2*time.Minute); err != nil {
		return Config{}, err
	}
	cfg.TelegramServerURL = strings.TrimRight(strings.TrimSpace(os.Getenv("PQ_TELEGRAM_API_URL")), "/")
	if cfg.HTTPTimeout, err = envDuration("PQ_HTTP_TIMEOUT", 5*time.Minute, 5*time.Second, time.Hour); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// DefaultWorkers — значение PQ_WORKERS по умолчанию с учётом числа ядер.
func DefaultWorkers() int {
	n := runtime.NumCPU()
	if n < 1 {
		return 1
	}
	if n > 4 {
		return 4
	}
	return n
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback, min, max int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: ожидается целое число, получено %q", key, raw)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("%s: значение %d вне диапазона [%d, %d]", key, v, min, max)
	}
	return v, nil
}

func envDuration(key string, fallback, min, max time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s: ожидается длительность вроде 700ms или 5m, получено %q", key, raw)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("%s: значение %s вне диапазона [%s, %s]", key, v, min, max)
	}
	return v, nil
}

func parseLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("PQ_LOG_LEVEL: неизвестный уровень %q (ожидается debug|info|warn|error)", raw)
	}
}
