package app

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/photoqualy/photoqualy/internal/config"
)

const testToken = "123:test"

func writeResult(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			base := 40 + (x*140)/w + (y*40)/h
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(base), G: uint8(base + 2), B: uint8(base + 4), A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

// fakeTelegram имитирует Bot API: отдаёт одно обновление с фото, принимает
// результат и сообщает о готовности итогового сообщения.
type fakeTelegram struct {
	t      *testing.T
	jpeg   []byte
	update models.Update

	mu            sync.Mutex
	updatesServed int
	docNames      []string
	docData       []byte
	messageTexts  []string
	summaryText   string
	summaryErr    chan struct{}
	doneOnce      sync.Once
}

func (f *fakeTelegram) handler(w http.ResponseWriter, r *http.Request) {
	// Скачивание файла: GET /file/bot<token>/<path>.
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/file/bot"+testToken+"/") {
		if strings.HasSuffix(r.URL.Path, "/photos/large.jpg") {
			_, _ = w.Write(f.jpeg)
			return
		}
		http.NotFound(w, r)
		return
	}

	method := strings.TrimPrefix(r.URL.Path, "/bot"+testToken+"/")
	if method == r.URL.Path {
		http.Error(w, "неизвестный путь "+r.URL.Path, http.StatusNotFound)
		return
	}
	if method != "getMe" {
		// Все методы библиотека шлёт multipart/form-data.
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "multipart: "+err.Error(), http.StatusBadRequest)
			return
		}
	}

	switch method {
	case "getMe":
		writeResult(w, models.BotFullInfo{ID: 1, IsBot: true, FirstName: "PhotoQualy", Username: "photoqualy_test_bot"})

	case "getUpdates":
		f.mu.Lock()
		first := f.updatesServed == 0
		if first {
			f.updatesServed++
		}
		f.mu.Unlock()
		if first {
			writeResult(w, []models.Update{f.update})
			return
		}
		// Долгий polling: висим до отмены запроса клиентом.
		select {
		case <-r.Context().Done():
		case <-f.summaryErr:
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":[]}`))

	case "getFile":
		if id := r.FormValue("file_id"); id != "large" {
			http.Error(w, `{"ok":false,"error_code":400,"description":"unknown file"}`, http.StatusBadRequest)
			return
		}
		writeResult(w, models.File{FileID: "large", FilePath: "photos/large.jpg", FileSize: int64(len(f.jpeg))})

	case "sendMessage":
		f.mu.Lock()
		f.messageTexts = append(f.messageTexts, r.FormValue("text"))
		f.mu.Unlock()
		writeResult(w, models.Message{ID: 1, Chat: models.Chat{ID: 100, Type: models.ChatTypePrivate}})

	case "sendChatAction":
		writeResult(w, true)

	case "sendDocument":
		file, header, err := r.FormFile("document")
		if err != nil {
			http.Error(w, "нет файла document: "+err.Error(), http.StatusBadRequest)
			return
		}
		data, _ := io.ReadAll(file)
		_ = file.Close()

		f.mu.Lock()
		f.docNames = append(f.docNames, header.Filename)
		f.docData = data
		f.mu.Unlock()
		writeResult(w, models.Message{ID: 2, Chat: models.Chat{ID: 100, Type: models.ChatTypePrivate}})

	case "editMessageText":
		f.mu.Lock()
		f.summaryText = r.FormValue("text")
		f.mu.Unlock()
		f.doneOnce.Do(func() { close(f.summaryErr) })
		writeResult(w, models.Message{ID: 1, Chat: models.Chat{ID: 100, Type: models.ChatTypePrivate}})

	default:
		f.t.Errorf("неожиданный метод Bot API: %s", method)
		http.Error(w, "unexpected method "+method, http.StatusNotFound)
	}
}

func TestRunProcessesPhotoAndStopsOnCancel(t *testing.T) {
	jpegData := testJPEG(t, 128, 96)
	fake := &fakeTelegram{t: t, jpeg: jpegData, summaryErr: make(chan struct{})}
	fake.update = models.Update{
		ID: 1,
		Message: &models.Message{
			ID:   5,
			Date: 1_700_000_000,
			Chat: models.Chat{ID: 100, Type: models.ChatTypePrivate},
			From: &models.User{ID: 7, IsBot: false, FirstName: "Test"},
			Photo: []models.PhotoSize{
				{FileID: "small", FileUniqueID: "s", Width: 64, Height: 48, FileSize: 100},
				{FileID: "large", FileUniqueID: "l", Width: 128, Height: 96, FileSize: len(jpegData)},
			},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	profilesFile := filepath.Join(t.TempDir(), "data", "profiles.json")
	cfg := config.Config{
		BotToken:          testToken,
		Workers:           1,
		BatchDebounce:     50 * time.Millisecond,
		MaxFilesPerBatch:  10,
		MaxFileSizeBytes:  20 << 20,
		MaxImagePixels:    30_000_000,
		ProfilesFile:      profilesFile,
		TelegramServerURL: srv.URL,
		HTTPTimeout:       30 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	runErr := make(chan error, 1)
	go func() { runErr <- Run(ctx, cfg, log) }()

	select {
	case <-fake.summaryErr:
	case err := <-runErr:
		t.Fatalf("Run завершился раньше времени: %v", err)
	case <-time.After(15 * time.Second):
		t.Fatalf("не дождались итогового сообщения; сообщения: %v", fake.messageTexts)
	}

	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run не завершился после отмены контекста")
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.docNames) != 1 || fake.docNames[0] != "photo_5.png" {
		t.Errorf("отправленные документы = %v, want [photo_5.png]", fake.docNames)
	}
	if !bytes.HasPrefix(fake.docData, []byte("\x89PNG\r\n\x1a\n")) {
		t.Errorf("документ не PNG")
	}
	if len(fake.messageTexts) != 1 || !strings.Contains(fake.messageTexts[0], "Принял: 1 файл") {
		t.Errorf("сообщения о ходе работы = %v", fake.messageTexts)
	}
	for _, want := range []string{"Готово: 1 из 1 файла", "Профиль: «Стандартный»", "Quality gate: 1 из 1 прошли"} {
		if !strings.Contains(fake.summaryText, want) {
			t.Errorf("итог не содержит %q:\n%s", want, fake.summaryText)
		}
	}
	if _, err := os.Stat(profilesFile); err != nil {
		t.Errorf("файл профилей не создан: %v", err)
	}
}
