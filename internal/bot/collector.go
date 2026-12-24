package bot

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// pendingItem — файл, ожидающий обработки в составе пакета.
type pendingItem struct {
	messageID int
	fileID    string
	name      string
	size      int64
}

// batchRequest — сформированный пакет файлов одного пользователя в одном чате.
type batchRequest struct {
	chatID       int64
	threadID     int
	userID       int64
	mediaGroupID string
	items        []pendingItem
}

type batchKey struct {
	chatID       int64
	threadID     int
	mediaGroupID string
}

type pendingBatch struct {
	ctx   context.Context
	req   batchRequest
	timer *time.Timer
	gen   uint64 // глобально уникальный номер последнего таймера пакета
}

// Collector объединяет файлы одного альбома Telegram (media_group_id) в один
// пакет. Telegram присылает элементы альбома отдельными сообщениями, поэтому
// пакет собирается до истечения debounce после последнего файла.
// Одиночные фото/документы без media_group_id обрабатываются сразу.
type Collector struct {
	mu       sync.Mutex
	pending  map[batchKey]*pendingBatch
	debounce time.Duration
	maxFiles int
	process  func(ctx context.Context, req batchRequest)
	log      *slog.Logger
	nextGen  atomic.Uint64 // глобальный счётчик поколений таймеров
}

// NewCollector создаёт сборщик пакетов. process вызывается для каждого
// готового пакета; maxFiles ограничивает размер пакета (при достижении лимита
// пакет отправляется в обработку немедленно).
func NewCollector(debounce time.Duration, maxFiles int, process func(ctx context.Context, req batchRequest), log *slog.Logger) *Collector {
	if debounce < 0 {
		debounce = 0
	}
	if maxFiles < 1 {
		maxFiles = 1
	}
	if log == nil {
		log = slog.Default()
	}
	return &Collector{
		pending:  make(map[batchKey]*pendingBatch),
		debounce: debounce,
		maxFiles: maxFiles,
		process:  process,
		log:      log,
	}
}

// Add добавляет файл в пакет. Для одиночного сообщения (без media_group_id)
// обработка запускается сразу в вызывающей горутине (в Telegram-библиотеке
// каждый обработчик и так выполняется в своей горутине).
func (c *Collector) Add(ctx context.Context, req batchRequest, item pendingItem) {
	if req.mediaGroupID == "" {
		req.items = []pendingItem{item}
		c.process(ctx, req)
		return
	}

	key := batchKey{chatID: req.chatID, threadID: req.threadID, mediaGroupID: req.mediaGroupID}

	c.mu.Lock()
	pb := c.pending[key]
	if pb == nil {
		pb = &pendingBatch{ctx: ctx}
		pb.req = req
		pb.req.items = nil
		c.pending[key] = pb
	}
	pb.ctx = ctx
	pb.req.items = append(pb.req.items, item)

	// Новый глобально уникальный gen делает все ранее запущенные таймеры
	// этого пакета устаревшими.
	gen := c.nextGen.Add(1)
	pb.gen = gen

	if len(pb.req.items) >= c.maxFiles {
		// Пакет заполнен — не ждём debounce.
		c.takeLocked(key, gen)
		reqReady := pb.req
		ctx := pb.ctx
		c.mu.Unlock()
		c.process(ctx, reqReady)
		return
	}

	if pb.timer != nil {
		pb.timer.Stop()
	}
	pb.timer = time.AfterFunc(c.debounce, func() { c.flush(key, gen) })
	c.mu.Unlock()
}

// flush срабатывает по таймеру debounce. Устаревшие таймеры (после добавления
// нового файла) игнорируются благодаря номеру поколения.
func (c *Collector) flush(key batchKey, gen uint64) {
	c.mu.Lock()
	pb := c.pending[key]
	if pb == nil || pb.gen != gen {
		c.mu.Unlock()
		return
	}
	c.takeLocked(key, gen)
	reqReady := pb.req
	ctx := pb.ctx
	c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		c.log.Debug("пакет пропущен: контекст отменён", "media_group_id", key.mediaGroupID, "err", err)
		return
	}
	c.process(ctx, reqReady)
}

// takeLocked извлекает пакет из ожидающих и останавливает таймер.
// Вызывается под c.mu.
func (c *Collector) takeLocked(key batchKey, gen uint64) {
	pb := c.pending[key]
	if pb == nil || pb.gen != gen {
		return
	}
	delete(c.pending, key)
	if pb.timer != nil {
		pb.timer.Stop()
		pb.timer = nil
	}
}

// Pending возвращает число пакетов, ожидающих отправки по таймеру.
func (c *Collector) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending)
}
