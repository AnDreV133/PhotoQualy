package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/photoqualy/photoqualy/internal/batch"
	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/quality"
)

const (
	mediaGroupLimit = 10 // максимум документов в одном sendMediaGroup
	downloadWorkers = 4  // параллельных скачиваний файлов пакета
	maxFailureLines = 10 // строк ошибок в итоговом сообщении
	maxRetryAfter   = 30 * time.Second
)

// fileReport — состояние обработки и доставки одного файла пакета.
type fileReport struct {
	name       string // исходное имя (для отчёта об ошибке)
	outputName string
	data       []byte
	width      int
	height     int
	metrics    quality.Metrics
	gate       processor.Gate
	duration   time.Duration
	errText    string // пользовательская причина ошибки; пусто — успех
	sent       bool
}

// runBatch обрабатывает один пакет: скачивает файлы, запускает движок,
// отправляет PNG-документы и обновляет сообщение о ходе работы итогами.
func (h *Handler) runBatch(ctx context.Context, req batchRequest) {
	start := time.Now()
	log := h.log.With(
		"chat_id", req.chatID,
		"user_id", req.userID,
		"files", len(req.items),
		"media_group_id", req.mediaGroupID,
	)
	log.Info("пакет принят в обработку")

	progressID := h.sendProgress(ctx, req, log)

	// 1. Скачивание файлов параллельно, с сохранением порядка.
	data, dlErrs := h.downloadAll(ctx, req.items)
	inputs := make([]batch.Input, 0, len(req.items))
	validIdx := make([]int, 0, len(req.items))
	for i, item := range req.items {
		if dlErrs[i] != nil {
			continue
		}
		validIdx = append(validIdx, i)
		inputs = append(inputs, batch.Input{Name: item.name, Data: data[i]})
	}

	reports := make([]fileReport, len(req.items))
	for i, item := range req.items {
		reports[i] = fileReport{name: item.name}
	}

	// 2. Обработка активным профилем пользователя.
	var (
		batchRes   batch.Result
		batchErr   error
		profileNam = "—"
		thresholds = processor.DefaultSettings().Quality
	)
	if len(inputs) > 0 {
		h.sendChatAction(ctx, req)
		batchRes, batchErr = h.batch.Run(ctx, req.userID, inputs)
	}
	if batchErr != nil {
		log.Error("ошибка пакетной обработки", "err", batchErr)
		for i := range reports {
			if dlErrs[i] == nil {
				reports[i].errText = "внутренняя ошибка обработки"
			}
		}
	} else if len(inputs) > 0 {
		profileNam = batchRes.Profile.Name
		thresholds = batchRes.Profile.Settings.Quality
	}

	for i, item := range req.items {
		if dlErrs[i] != nil {
			log.Warn("не удалось скачать файл", "file", item.name, "err", dlErrs[i])
			reports[i].errText = describeDownloadError(dlErrs[i], h.maxFileSize)
		}
	}
	if batchErr == nil {
		for j, idx := range validIdx {
			it := batchRes.Items[j]
			r := &reports[idx]
			if !it.OK() {
				log.Warn("не удалось обработать файл", "file", it.InputName, "err", it.Err)
				r.errText = describeProcessError(it.Err)
				continue
			}
			r.outputName = it.OutputName
			r.data = it.Data
			r.width, r.height = it.Width, it.Height
			r.metrics = it.Metrics
			r.gate = it.Gate
			r.duration = it.Duration
		}
	}

	// Освобождаем исходные данные до отправки — они больше не нужны.
	data = nil
	inputs = nil

	// 3. Отправка результатов.
	h.sendResults(ctx, req, reports, log)

	// 4. Итоговое сообщение.
	total := time.Since(start)
	summary := summarizeReports(reports, total)
	failures := failuresFromReports(reports)
	text := summaryText(summary, profileNam, thresholds, failures)
	h.finishProgress(ctx, req, progressID, text, log)

	log.Info("пакет обработан",
		"succeeded", summary.Succeeded,
		"failed", summary.Failed,
		"gate_passed", summary.GatePassed,
		"duration", total)
}

func (h *Handler) downloadAll(ctx context.Context, items []pendingItem) ([][]byte, []error) {
	data := make([][]byte, len(items))
	errs := make([]error, len(items))
	sem := make(chan struct{}, downloadWorkers)
	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			data[i], errs[i] = h.downloader.Download(ctx, items[i].fileID)
		}(i)
	}
	wg.Wait()
	return data, errs
}

func (h *Handler) sendResults(ctx context.Context, req batchRequest, reports []fileReport, log *slog.Logger) {
	pending := make([]*fileReport, 0, len(reports))
	for i := range reports {
		if reports[i].errText == "" && len(reports[i].data) > 0 {
			pending = append(pending, &reports[i])
		}
	}

	for start := 0; start < len(pending); start += mediaGroupLimit {
		end := start + mediaGroupLimit
		if end > len(pending) {
			end = len(pending)
		}
		chunk := pending[start:end]

		if len(chunk) == 1 {
			h.deliverDocument(ctx, req, chunk[0], log)
			continue
		}

		err := h.sendMediaGroupChunk(ctx, req, chunk)
		if err == nil {
			for _, r := range chunk {
				r.sent = true
				r.data = nil
			}
			continue
		}
		log.Warn("sendMediaGroup не удался, отправляю файлы по одному", "err", err)
		for _, r := range chunk {
			h.deliverDocument(ctx, req, r, log)
		}
	}
}

func (h *Handler) deliverDocument(ctx context.Context, req batchRequest, r *fileReport, log *slog.Logger) {
	err := h.sendDocument(ctx, req, r)
	if err != nil {
		log.Warn("не удалось отправить файл", "file", r.outputName, "err", err)
		r.errText = "не удалось отправить файл в чат"
		r.data = nil
		return
	}
	r.sent = true
	r.data = nil
}

func (h *Handler) sendDocument(ctx context.Context, req batchRequest, r *fileReport) error {
	caption := documentCaption(r.outputName, r.width, r.height, len(r.data), r.metrics, r.gate, r.duration)
	return retry(ctx, h.log, "sendDocument", func() error {
		_, err := h.api.SendDocument(ctx, &tg.SendDocumentParams{
			ChatID:          req.chatID,
			MessageThreadID: req.threadID,
			Document: &models.InputFileUpload{
				Filename: r.outputName,
				Data:     bytes.NewReader(r.data),
			},
			Caption: caption,
		})
		return err
	})
}

func (h *Handler) sendMediaGroupChunk(ctx context.Context, req batchRequest, chunk []*fileReport) error {
	return retry(ctx, h.log, "sendMediaGroup", func() error {
		media := make([]models.InputMedia, len(chunk))
		for i, r := range chunk {
			media[i] = &models.InputMediaDocument{
				Media:           "attach://" + r.outputName,
				MediaAttachment: bytes.NewReader(r.data),
				Caption:         documentCaption(r.outputName, r.width, r.height, len(r.data), r.metrics, r.gate, r.duration),
			}
		}
		_, err := h.api.SendMediaGroup(ctx, &tg.SendMediaGroupParams{
			ChatID:          req.chatID,
			MessageThreadID: req.threadID,
			Media:           media,
		})
		return err
	})
}

func (h *Handler) sendProgress(ctx context.Context, req batchRequest, log *slog.Logger) int {
	params := &tg.SendMessageParams{
		ChatID:          req.chatID,
		MessageThreadID: req.threadID,
		Text:            progressText(len(req.items)),
	}
	if len(req.items) > 0 && req.items[0].messageID > 0 {
		params.ReplyParameters = &models.ReplyParameters{
			MessageID:                req.items[0].messageID,
			AllowSendingWithoutReply: true,
		}
	}
	var msg *models.Message
	err := retry(ctx, log, "sendMessage", func() error {
		var err error
		msg, err = h.api.SendMessage(ctx, params)
		return err
	})
	if err != nil {
		log.Warn("не удалось отправить сообщение о начале обработки", "err", err)
		return 0
	}
	if msg == nil {
		return 0
	}
	return msg.ID
}

func (h *Handler) finishProgress(ctx context.Context, req batchRequest, progressID int, text string, log *slog.Logger) {
	if progressID != 0 {
		err := retry(ctx, log, "editMessageText", func() error {
			_, err := h.api.EditMessageText(ctx, &tg.EditMessageTextParams{
				ChatID:    req.chatID,
				MessageID: progressID,
				Text:      text,
			})
			return err
		})
		if err == nil {
			return
		}
		log.Warn("не удалось обновить итоговое сообщение, отправляю новое", "err", err)
	}

	params := &tg.SendMessageParams{
		ChatID:          req.chatID,
		MessageThreadID: req.threadID,
		Text:            text,
	}
	if len(req.items) > 0 && req.items[0].messageID > 0 {
		params.ReplyParameters = &models.ReplyParameters{
			MessageID:                req.items[0].messageID,
			AllowSendingWithoutReply: true,
		}
	}
	if err := retry(ctx, log, "sendMessage", func() error {
		_, err := h.api.SendMessage(ctx, params)
		return err
	}); err != nil {
		log.Warn("не удалось отправить итоговое сообщение", "err", err)
	}
}

func (h *Handler) sendChatAction(ctx context.Context, req batchRequest) {
	_, _ = h.api.SendChatAction(ctx, &tg.SendChatActionParams{
		ChatID:          req.chatID,
		MessageThreadID: req.threadID,
		Action:          models.ChatActionUploadDocument,
	})
}

// retry повторяет операцию при Telegram rate limit (429 Too Many Requests).
func retry(ctx context.Context, log *slog.Logger, op string, fn func() error) error {
	const maxAttempts = 4
	var err error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err = fn()
		if err == nil {
			return nil
		}
		var rateLimit *tg.TooManyRequestsError
		if !errors.As(err, &rateLimit) {
			return err
		}
		wait := time.Duration(rateLimit.RetryAfter) * time.Second
		if wait <= 0 {
			wait = time.Second
		}
		if wait > maxRetryAfter {
			wait = maxRetryAfter
		}
		log.Warn("Telegram ограничил частоту запросов", "op", op, "retry_after", wait, "attempt", attempt)
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func summarizeReports(reports []fileReport, total time.Duration) batchSummary {
	s := batchSummary{Total: len(reports), TotalDuration: total}
	for _, r := range reports {
		if r.errText != "" || !r.sent {
			s.Failed++
			continue
		}
		s.Succeeded++
		if r.gate.Passed {
			s.GatePassed++
		}
		s.AvgPSNR += r.metrics.PSNR
		s.AvgSSIM += r.metrics.SSIM
		s.AvgDeltaE += r.metrics.DeltaE
	}
	if s.Succeeded > 0 {
		n := float64(s.Succeeded)
		s.AvgPSNR /= n
		s.AvgSSIM /= n
		s.AvgDeltaE /= n
	}
	return s
}

func failuresFromReports(reports []fileReport) []failureLine {
	var out []failureLine
	for _, r := range reports {
		if r.errText == "" {
			continue
		}
		name := r.name
		if r.outputName != "" {
			name = r.outputName
		}
		out = append(out, failureLine{name: name, reason: r.errText})
	}
	return out
}

func describeDownloadError(err error, maxSize int64) string {
	switch {
	case errors.Is(err, ErrFileTooLarge):
		return fmt.Sprintf("файл больше лимита %s", formatLimit(maxSize))
	case errors.Is(err, ErrEmptyFile):
		return "пустой файл"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "загрузка отменена"
	default:
		return "не удалось скачать файл из Telegram"
	}
}

func describeProcessError(err error) string {
	switch {
	case errors.Is(err, processor.ErrUnsupportedFormat):
		return "формат не поддерживается"
	case errors.Is(err, processor.ErrTooLarge):
		return "слишком много пикселей (превышен лимит)"
	case errors.Is(err, processor.ErrCorruptImage):
		return "файл повреждён или не является изображением"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "обработка отменена"
	default:
		return "внутренняя ошибка обработки"
	}
}
