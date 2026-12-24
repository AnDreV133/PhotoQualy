package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	tg "github.com/go-telegram/bot"
)

var (
	// ErrFileTooLarge — файл превышает настроенный лимит размера.
	ErrFileTooLarge = errors.New("файл слишком большой")
	// ErrEmptyFile — Telegram вернул пустой файл.
	ErrEmptyFile = errors.New("пустой файл")
)

// Downloader скачивает файлы из Telegram по file_id с ограничением размера.
type Downloader struct {
	api     API
	client  *http.Client
	maxSize int64
}

// NewDownloader создаёт загрузчик. maxSize <= 0 — без ограничения.
func NewDownloader(api API, client *http.Client, maxSize int64) *Downloader {
	if client == nil {
		client = http.DefaultClient
	}
	return &Downloader{api: api, client: client, maxSize: maxSize}
}

// MaxSize возвращает лимит размера файла в байтах.
func (d *Downloader) MaxSize() int64 { return d.maxSize }

// Download получает метаданные файла и скачивает его содержимое.
func (d *Downloader) Download(ctx context.Context, fileID string) ([]byte, error) {
	file, err := d.api.GetFile(ctx, &tg.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, fmt.Errorf("getFile: %w", err)
	}
	if file == nil || file.FilePath == "" {
		return nil, fmt.Errorf("getFile: пустой путь к файлу")
	}
	if d.maxSize > 0 && file.FileSize > d.maxSize {
		return nil, fmt.Errorf("%w: %d байт (лимит %d)", ErrFileTooLarge, file.FileSize, d.maxSize)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.api.FileDownloadLink(file), nil)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	if d.maxSize > 0 && resp.ContentLength > d.maxSize {
		return nil, fmt.Errorf("%w: %d байт (лимит %d)", ErrFileTooLarge, resp.ContentLength, d.maxSize)
	}

	limit := d.maxSize
	if limit <= 0 {
		limit = 1 << 40 // заведомо больше любого файла Telegram
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w (лимит %d байт)", ErrFileTooLarge, limit)
	}
	if len(data) == 0 {
		return nil, ErrEmptyFile
	}
	return data, nil
}
