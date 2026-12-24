package bot

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/photoqualy/photoqualy/internal/batch"
	"github.com/photoqualy/photoqualy/internal/profile"
)

// Deps — зависимости обработчика сообщений.
type Deps struct {
	API         API
	Batch       *batch.Service
	Profiles    *profile.Service
	Downloader  *Downloader
	Logger      *slog.Logger
	Debounce    time.Duration
	MaxFiles    int
	MaxFileSize int64 // байт; <= 0 — без ограничения
}

// Handler принимает обновления Telegram, собирает альбомы и запускает обработку.
type Handler struct {
	api         API
	batch       *batch.Service
	profiles    *profile.Service
	downloader  *Downloader
	log         *slog.Logger
	maxFiles    int
	maxFileSize int64
	collector   *Collector

	// Учёт выполняющихся пакетов для корректного завершения работы.
	dispatchMu sync.Mutex
	closed     bool
	wg         sync.WaitGroup
}

// New создаёт обработчик.
func New(deps Deps) *Handler {
	log := deps.Logger
	if log == nil {
		log = slog.Default()
	}
	maxFiles := deps.MaxFiles
	if maxFiles < 1 {
		maxFiles = 10
	}
	h := &Handler{
		api:         deps.API,
		batch:       deps.Batch,
		profiles:    deps.Profiles,
		downloader:  deps.Downloader,
		log:         log,
		maxFiles:    maxFiles,
		maxFileSize: deps.MaxFileSize,
	}
	h.collector = NewCollector(deps.Debounce, maxFiles, h.dispatch, log)
	return h
}

// Register регистрирует обработчики в библиотеке Telegram-бота.
func (h *Handler) Register(b *tg.Bot) {
	b.RegisterHandler(tg.HandlerTypeMessageText, "start", tg.MatchTypeCommandStartOnly, h.onStart)
	b.RegisterHandler(tg.HandlerTypeMessageText, "help", tg.MatchTypeCommand, h.onHelp)
	b.RegisterHandler(tg.HandlerTypeMessageText, "profile", tg.MatchTypeCommand, h.onProfile)
	b.RegisterHandlerMatchFunc(isMediaMessage, h.onMediaMessage)
	b.RegisterHandlerMatchFunc(isOtherMessage, h.onOtherMessage)
}

// Wait запрещает запуск новых пакетов и блокирует до завершения уже
// выполняющихся.
func (h *Handler) Wait() {
	h.dispatchMu.Lock()
	h.closed = true
	h.dispatchMu.Unlock()
	h.wg.Wait()
}

// Collector возвращает сборщик пакетов (нужен для диагностики и тестов).
func (h *Handler) Collector() *Collector { return h.collector }

// dispatch выполняет пакет синхронно в текущей горутине: для одиночных файлов
// это горутина обработчика Telegram, для альбомов — горутина таймера debounce.
func (h *Handler) dispatch(ctx context.Context, req batchRequest) {
	h.dispatchMu.Lock()
	if h.closed {
		h.dispatchMu.Unlock()
		return
	}
	h.wg.Add(1)
	h.dispatchMu.Unlock()
	defer h.wg.Done()

	h.runBatch(ctx, req)
}

func isMediaMessage(update *models.Update) bool {
	msg := update.Message
	if msg == nil {
		return false
	}
	return len(msg.Photo) > 0 || msg.Document != nil
}

func isOtherMessage(update *models.Update) bool {
	msg := update.Message
	return msg != nil && msg.Chat.Type == models.ChatTypePrivate
}

func (h *Handler) onStart(ctx context.Context, _ *tg.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil {
		return
	}
	h.log.Info("команда /start",
		"user_id", userID(msg),
		"chat_id", msg.Chat.ID,
		"payload", commandPayload(msg.Text))
	h.reply(ctx, msg, startText(h.maxFiles, h.maxFileSize))
}

func (h *Handler) onHelp(ctx context.Context, _ *tg.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil {
		return
	}
	h.reply(ctx, msg, helpText(h.maxFiles, h.maxFileSize))
}

func (h *Handler) onProfile(ctx context.Context, _ *tg.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil {
		return
	}
	uid := userID(msg)
	p, err := h.profiles.Active(ctx, uid)
	if err != nil {
		h.log.Error("не удалось получить профиль", "user_id", uid, "err", err)
		h.reply(ctx, msg, "Не удалось получить профиль. Попробуй ещё раз чуть позже.")
		return
	}
	count := 1
	if list, err := h.profiles.List(ctx, uid); err == nil {
		count = len(list)
	}
	h.reply(ctx, msg, profileText(p, count))
}

func (h *Handler) onMediaMessage(ctx context.Context, _ *tg.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.From == nil {
		return
	}
	item, ok := extractMediaItem(msg)
	if !ok {
		return
	}
	if msg.Document != nil && !isImageDocument(msg.Document) {
		// Не-изображения не отправляем в обработку: в личке подсказываем формат,
		// в группах просто игнорируем, чтобы не засорять чат.
		if msg.Chat.Type == models.ChatTypePrivate {
			h.reply(ctx, msg, unsupportedMediaText(h.maxFiles, h.maxFileSize))
		}
		return
	}
	req := batchRequest{
		chatID:       msg.Chat.ID,
		threadID:     msg.MessageThreadID,
		userID:       msg.From.ID,
		mediaGroupID: msg.MediaGroupID,
	}
	h.collector.Add(ctx, req, item)
}

func (h *Handler) onOtherMessage(ctx context.Context, _ *tg.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil {
		return
	}
	if strings.HasPrefix(strings.TrimSpace(msg.Text), "/") {
		h.reply(ctx, msg, unknownCommandText())
		return
	}
	h.reply(ctx, msg, privateHintText())
}

func (h *Handler) reply(ctx context.Context, msg *models.Message, text string) {
	_, err := h.api.SendMessage(ctx, &tg.SendMessageParams{
		ChatID:          msg.Chat.ID,
		MessageThreadID: msg.MessageThreadID,
		Text:            text,
		ReplyParameters: &models.ReplyParameters{
			MessageID:                msg.ID,
			AllowSendingWithoutReply: true,
		},
	})
	if err != nil {
		h.log.Warn("не удалось отправить ответ", "chat_id", msg.Chat.ID, "err", err)
	}
}

// extractMediaItem выбирает файл для обработки: самое большое фото из набора
// или документ. Для фото имя синтезируется из номера сообщения.
func extractMediaItem(msg *models.Message) (pendingItem, bool) {
	if len(msg.Photo) > 0 {
		best := msg.Photo[0]
		for _, p := range msg.Photo[1:] {
			if p.Width*p.Height > best.Width*best.Height {
				best = p
			}
		}
		if best.FileID == "" {
			return pendingItem{}, false
		}
		return pendingItem{
			messageID: msg.ID,
			fileID:    best.FileID,
			name:      fmt.Sprintf("photo_%d.jpg", msg.ID),
			size:      int64(best.FileSize),
		}, true
	}
	if msg.Document != nil && msg.Document.FileID != "" {
		name := strings.TrimSpace(msg.Document.FileName)
		if name == "" {
			name = fmt.Sprintf("document_%d", msg.ID)
		}
		return pendingItem{
			messageID: msg.ID,
			fileID:    msg.Document.FileID,
			name:      name,
			size:      msg.Document.FileSize,
		}, true
	}
	return pendingItem{}, false
}

// isImageDocument отсекает заведомо неподходящие документы (PDF, архивы,
// видео). HEIC/HEIF/AVIF пропускаем, чтобы обработчик вернул понятную ошибку
// формата в итоговом отчёте.
func isImageDocument(doc *models.Document) bool {
	mime := strings.ToLower(strings.TrimSpace(doc.MimeType))
	if i := strings.IndexByte(mime, ';'); i >= 0 {
		mime = strings.TrimSpace(mime[:i])
	}
	if strings.HasPrefix(mime, "image/") {
		return true
	}
	if mime != "" && mime != "application/octet-stream" {
		return false
	}
	switch strings.ToLower(filepath.Ext(doc.FileName)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".tif", ".tiff", ".bmp", ".gif", ".heic", ".heif", ".avif":
		return true
	}
	return false
}

func commandPayload(text string) string {
	fields := strings.Fields(text)
	if len(fields) > 1 {
		return fields[1]
	}
	return ""
}

func userID(msg *models.Message) int64 {
	if msg.From == nil {
		return 0
	}
	return msg.From.ID
}
