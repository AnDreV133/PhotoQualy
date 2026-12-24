// Package app собирает зависимости приложения и запускает Telegram-бота.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/photoqualy/photoqualy/internal/batch"
	"github.com/photoqualy/photoqualy/internal/bot"
	"github.com/photoqualy/photoqualy/internal/config"
	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
)

const (
	// pollTimeout — таймаут long polling getUpdates в Telegram Bot API.
	pollTimeout = 60 * time.Second
	// shutdownGrace — сколько ждать завершения уже запущенных обработчиков
	// после отмены контекста.
	shutdownGrace = 15 * time.Second
	// minClientTimeout — минимальный таймаут HTTP-клиента: он должен быть
	// заметно больше pollTimeout, иначе long polling будет обрываться.
	minClientTimeout = pollTimeout + 30*time.Second
)

// Run запускает бота и блокируется до отмены ctx. После остановки polling
// дожидается завершения уже принятых в обработку пакетов.
func Run(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	if log == nil {
		log = slog.Default()
	}

	store, err := profile.NewFileStore(cfg.ProfilesFile)
	if err != nil {
		return fmt.Errorf("хранилище профилей: %w", err)
	}
	profiles := profile.NewService(store, processor.DefaultSettings())
	proc := processor.New(cfg.MaxImagePixels)
	batchSvc := batch.NewService(proc, profiles, cfg.Workers)

	clientTimeout := cfg.HTTPTimeout
	if clientTimeout < minClientTimeout {
		clientTimeout = minClientTimeout
	}
	apiClient := &http.Client{Timeout: clientTimeout}

	options := []tg.Option{
		tg.WithHTTPClient(pollTimeout, apiClient),
		tg.WithErrorsHandler(func(err error) {
			log.Warn("ошибка Telegram API", "err", err)
		}),
		tg.WithShutdownGrace(shutdownGrace),
		tg.WithAllowedUpdates(tg.AllowedUpdates{models.AllowedUpdateMessage}),
	}
	if cfg.TelegramServerURL != "" {
		options = append(options, tg.WithServerURL(cfg.TelegramServerURL))
	}
	tgBot, err := tg.New(cfg.BotToken, options...)
	if err != nil {
		return fmt.Errorf("инициализация Telegram-бота: %w", err)
	}

	downloader := bot.NewDownloader(tgBot, apiClient, cfg.MaxFileSizeBytes)
	handler := bot.New(bot.Deps{
		API:         tgBot,
		Batch:       batchSvc,
		Profiles:    profiles,
		Downloader:  downloader,
		Logger:      log,
		Debounce:    cfg.BatchDebounce,
		MaxFiles:    cfg.MaxFilesPerBatch,
		MaxFileSize: cfg.MaxFileSizeBytes,
	})
	handler.Register(tgBot)

	me, err := tgBot.GetMe(ctx)
	if err != nil {
		return fmt.Errorf("проверка подключения к Telegram (getMe): %w", err)
	}
	log.Info("бот запущен",
		"username", me.Username,
		"bot_id", me.ID,
		"workers", cfg.Workers,
		"batch_debounce", cfg.BatchDebounce,
		"max_files_per_batch", cfg.MaxFilesPerBatch,
		"max_file_mb", cfg.MaxFileSizeBytes>>20,
		"max_image_pixels", cfg.MaxImagePixels,
		"profiles_file", cfg.ProfilesFile,
	)

	tgBot.Start(ctx)
	handler.Wait()
	log.Info("бот остановлен")
	return nil
}
