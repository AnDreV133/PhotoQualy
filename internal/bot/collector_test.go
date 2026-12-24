package bot

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type collectedBatch struct {
	req batchRequest
	at  time.Time
}

type batchSink struct {
	mu      sync.Mutex
	batches []collectedBatch
}

func (s *batchSink) process(_ context.Context, req batchRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches = append(s.batches, collectedBatch{req: req, at: time.Now()})
}

func (s *batchSink) snapshot() []collectedBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]collectedBatch, len(s.batches))
	copy(out, s.batches)
	return out
}

func waitForBatches(t *testing.T, sink *batchSink, n int, timeout time.Duration) []collectedBatch {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := sink.snapshot()
		if len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("ожидалось пакетов: %d, получено: %d", n, len(got))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCollectorSingleItemImmediate(t *testing.T) {
	sink := &batchSink{}
	c := NewCollector(10*time.Second, 10, sink.process, discardLogger())

	ctx := context.Background()
	req := batchRequest{chatID: 1, userID: 2}
	c.Add(ctx, req, pendingItem{messageID: 5, fileID: "f", name: "a.jpg"})

	got := sink.snapshot()
	if len(got) != 1 {
		t.Fatalf("одиночный файл должен обрабатываться сразу, пакетов: %d", len(got))
	}
	if len(got[0].req.items) != 1 || got[0].req.items[0].fileID != "f" {
		t.Errorf("неожиданный пакет: %+v", got[0].req)
	}
	if c.Pending() != 0 {
		t.Errorf("Pending = %d, want 0", c.Pending())
	}
}

func TestCollectorAlbumDebounceAndOrder(t *testing.T) {
	sink := &batchSink{}
	c := NewCollector(50*time.Millisecond, 10, sink.process, discardLogger())

	ctx := context.Background()
	req := batchRequest{chatID: 1, userID: 2, mediaGroupID: "g1"}
	for i, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		c.Add(ctx, req, pendingItem{messageID: 10 + i, fileID: name, name: name})
		if i < 2 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	if c.Pending() != 1 {
		t.Fatalf("Pending = %d, want 1", c.Pending())
	}
	if got := sink.snapshot(); len(got) != 0 {
		t.Fatalf("альбом не должен обрабатываться до истечения debounce: %+v", got)
	}

	got := waitForBatches(t, sink, 1, time.Second)
	if len(got[0].req.items) != 3 {
		t.Fatalf("в пакете %d файлов, want 3", len(got[0].req.items))
	}
	for i, name := range []string{"a.jpg", "b.jpg", "c.jpg"} {
		if got[0].req.items[i].name != name || got[0].req.items[i].messageID != 10+i {
			t.Errorf("item[%d] = %+v", i, got[0].req.items[i])
		}
	}
	if c.Pending() != 0 {
		t.Errorf("Pending после отправки = %d", c.Pending())
	}
	if got[0].req.mediaGroupID != "g1" || got[0].req.chatID != 1 || got[0].req.userID != 2 {
		t.Errorf("метаданные пакета потеряны: %+v", got[0].req)
	}
}

func TestCollectorStaleTimerDoesNotFlushEarly(t *testing.T) {
	sink := &batchSink{}
	debounce := 100 * time.Millisecond
	c := NewCollector(debounce, 10, sink.process, discardLogger())

	ctx := context.Background()
	req := batchRequest{chatID: 1, userID: 2, mediaGroupID: "g1"}
	start := time.Now()
	c.Add(ctx, req, pendingItem{messageID: 1, fileID: "a", name: "a.jpg"})
	time.Sleep(40 * time.Millisecond)
	c.Add(ctx, req, pendingItem{messageID: 2, fileID: "b", name: "b.jpg"})

	// Старый таймер сработал бы через ~100 мс от первого файла; новый — через
	// ~140 мс. Проверяем, что раньше нового срока пакет не отправлен.
	time.Sleep(80 * time.Millisecond) // ~120 мс от старта, 80 мс после второго файла
	if got := sink.snapshot(); len(got) != 0 {
		t.Fatalf("пакет отправлен раньше debounce после последнего файла: %+v", got)
	}
	got := waitForBatches(t, sink, 1, time.Second)
	if len(got[0].req.items) != 2 {
		t.Errorf("в пакете %d файлов, want 2", len(got[0].req.items))
	}
	if elapsed := got[0].at.Sub(start); elapsed < debounce+40*time.Millisecond-10*time.Millisecond {
		t.Errorf("пакет отправлен через %s, ожидалось не раньше %s", elapsed, debounce+40*time.Millisecond)
	}
}

func TestCollectorMaxFilesFlushesImmediately(t *testing.T) {
	sink := &batchSink{}
	c := NewCollector(10*time.Second, 3, sink.process, discardLogger())

	ctx := context.Background()
	req := batchRequest{chatID: 1, userID: 2, mediaGroupID: "g1"}
	start := time.Now()
	for i := 0; i < 3; i++ {
		c.Add(ctx, req, pendingItem{messageID: i + 1, fileID: "f", name: "f.jpg"})
	}
	got := sink.snapshot()
	if len(got) != 1 || len(got[0].req.items) != 3 {
		t.Fatalf("при достижении лимита пакет должен уйти сразу: %+v", got)
	}
	if elapsed := got[0].at.Sub(start); elapsed > time.Second {
		t.Errorf("пакет ушёл через %s, хотя должен был сразу", elapsed)
	}
	if c.Pending() != 0 {
		t.Errorf("Pending = %d, want 0", c.Pending())
	}

	// Следующий файл начинает новый пакет.
	c.Add(ctx, req, pendingItem{messageID: 4, fileID: "f", name: "f.jpg"})
	if c.Pending() != 1 {
		t.Errorf("Pending для нового пакета = %d, want 1", c.Pending())
	}
}

func TestCollectorSeparatesKeys(t *testing.T) {
	sink := &batchSink{}
	c := NewCollector(30*time.Millisecond, 10, sink.process, discardLogger())
	ctx := context.Background()

	c.Add(ctx, batchRequest{chatID: 1, userID: 1, mediaGroupID: "g1"}, pendingItem{messageID: 1, fileID: "a", name: "a.jpg"})
	c.Add(ctx, batchRequest{chatID: 2, userID: 2, mediaGroupID: "g1"}, pendingItem{messageID: 2, fileID: "b", name: "b.jpg"})
	c.Add(ctx, batchRequest{chatID: 1, userID: 1, mediaGroupID: "g2"}, pendingItem{messageID: 3, fileID: "c", name: "c.jpg"})

	if c.Pending() != 3 {
		t.Fatalf("Pending = %d, want 3", c.Pending())
	}
	got := waitForBatches(t, sink, 3, time.Second)
	seen := map[string]bool{}
	for _, b := range got {
		if len(b.req.items) != 1 {
			t.Errorf("пакеты разных альбомов смешались: %+v", b.req)
		}
		seen[b.req.items[0].fileID] = true
	}
	if !seen["a"] || !seen["b"] || !seen["c"] {
		t.Errorf("потеряны пакеты: %v", seen)
	}
}

func TestCollectorSkipsCanceledContext(t *testing.T) {
	sink := &batchSink{}
	c := NewCollector(20*time.Millisecond, 10, sink.process, discardLogger())

	ctx, cancel := context.WithCancel(context.Background())
	c.Add(ctx, batchRequest{chatID: 1, userID: 2, mediaGroupID: "g1"}, pendingItem{messageID: 1, fileID: "a", name: "a.jpg"})
	cancel()

	time.Sleep(80 * time.Millisecond)
	if got := sink.snapshot(); len(got) != 0 {
		t.Errorf("отменённый пакет не должен обрабатываться: %+v", got)
	}
}
