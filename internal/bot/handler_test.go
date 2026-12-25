package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/photoqualy/photoqualy/internal/batch"
	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
)

var pngMagic = []byte("\x89PNG\r\n\x1a\n")

// --- фейковый Telegram API ---

type sentMessage struct {
	chatID  int64
	thread  int
	text    string
	replyTo int
}

type editCall struct {
	chatID    int64
	messageID int
	text      string
}

type sentDocument struct {
	chatID   int64
	thread   int
	filename string
	caption  string
	data     []byte
}

type fakeAPI struct {
	serverURL string

	mu        sync.Mutex
	messages  []sentMessage
	edits     []editCall
	docs      []sentDocument
	groups    [][]sentDocument
	actions   []models.ChatAction
	nextMsgID int

	files map[string]*models.File // fileID -> метаданные файла

	messageCalls   int
	editCalls      int
	docCalls       int
	groupCalls     int
	sendMessageFn  func(call int, p *tg.SendMessageParams) error
	editFn         func(call int, p *tg.EditMessageTextParams) error
	sendDocumentFn func(call int, p *tg.SendDocumentParams) error
	sendGroupFn    func(call int, p *tg.SendMediaGroupParams) error
}

func chatIDOf(v any) int64 {
	switch c := v.(type) {
	case int64:
		return c
	case int:
		return int64(c)
	default:
		return 0
	}
}

func replyToID(p *models.ReplyParameters) int {
	if p == nil {
		return 0
	}
	return p.MessageID
}

func (f *fakeAPI) SendMessage(ctx context.Context, p *tg.SendMessageParams) (*models.Message, error) {
	f.mu.Lock()
	f.messageCalls++
	call := f.messageCalls
	fn := f.sendMessageFn
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fn != nil {
		if err := fn(call, p); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, sentMessage{
		chatID:  chatIDOf(p.ChatID),
		thread:  p.MessageThreadID,
		text:    p.Text,
		replyTo: replyToID(p.ReplyParameters),
	})
	f.nextMsgID++
	return &models.Message{ID: f.nextMsgID, Chat: models.Chat{ID: chatIDOf(p.ChatID)}}, nil
}

func (f *fakeAPI) EditMessageText(ctx context.Context, p *tg.EditMessageTextParams) (*models.Message, error) {
	f.mu.Lock()
	f.editCalls++
	call := f.editCalls
	fn := f.editFn
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fn != nil {
		if err := fn(call, p); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.edits = append(f.edits, editCall{chatID: chatIDOf(p.ChatID), messageID: p.MessageID, text: p.Text})
	return &models.Message{ID: p.MessageID}, nil
}

func (f *fakeAPI) SendDocument(ctx context.Context, p *tg.SendDocumentParams) (*models.Message, error) {
	upload, ok := p.Document.(*models.InputFileUpload)
	if !ok {
		return nil, fmt.Errorf("fakeAPI: неожиданный тип документа %T", p.Document)
	}
	data, err := io.ReadAll(upload.Data)
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.docCalls++
	call := f.docCalls
	fn := f.sendDocumentFn
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fn != nil {
		if err := fn(call, p); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs = append(f.docs, sentDocument{
		chatID:   chatIDOf(p.ChatID),
		thread:   p.MessageThreadID,
		filename: upload.Filename,
		caption:  p.Caption,
		data:     data,
	})
	f.nextMsgID++
	return &models.Message{ID: f.nextMsgID}, nil
}

func (f *fakeAPI) SendMediaGroup(ctx context.Context, p *tg.SendMediaGroupParams) ([]*models.Message, error) {
	f.mu.Lock()
	f.groupCalls++
	call := f.groupCalls
	fn := f.sendGroupFn
	f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if fn != nil {
		if err := fn(call, p); err != nil {
			return nil, err
		}
	}
	group := make([]sentDocument, 0, len(p.Media))
	for _, m := range p.Media {
		media, ok := m.(*models.InputMediaDocument)
		if !ok {
			return nil, fmt.Errorf("fakeAPI: неожиданный тип медиа %T", m)
		}
		data, err := io.ReadAll(media.MediaAttachment)
		if err != nil {
			return nil, err
		}
		group = append(group, sentDocument{
			chatID:   chatIDOf(p.ChatID),
			thread:   p.MessageThreadID,
			filename: strings.TrimPrefix(media.Media, "attach://"),
			caption:  media.Caption,
			data:     data,
		})
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groups = append(f.groups, group)
	msgs := make([]*models.Message, len(group))
	for i := range group {
		f.nextMsgID++
		msgs[i] = &models.Message{ID: f.nextMsgID}
	}
	return msgs, nil
}

func (f *fakeAPI) SendChatAction(ctx context.Context, p *tg.SendChatActionParams) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, p.Action)
	return true, nil
}

func (f *fakeAPI) GetFile(ctx context.Context, p *tg.GetFileParams) (*models.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[p.FileID]
	if !ok {
		return nil, fmt.Errorf("fakeAPI: файл %q не найден", p.FileID)
	}
	cp := *file
	return &cp, nil
}

func (f *fakeAPI) FileDownloadLink(file *models.File) string {
	return f.serverURL + "/" + strings.TrimPrefix(file.FilePath, "/")
}

func (f *fakeAPI) sentMessages() []sentMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentMessage(nil), f.messages...)
}

func (f *fakeAPI) sentEdits() []editCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]editCall(nil), f.edits...)
}

func (f *fakeAPI) sentDocs() []sentDocument {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]sentDocument(nil), f.docs...)
}

func (f *fakeAPI) sentGroups() [][]sentDocument {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([][]sentDocument, len(f.groups))
	for i, g := range f.groups {
		out[i] = append([]sentDocument(nil), g...)
	}
	return out
}

var _ API = (*fakeAPI)(nil)

// --- тестовое окружение ---

type testEnv struct {
	api      *fakeAPI
	handler  *Handler
	profiles *profile.Service

	mu    sync.Mutex
	files map[string][]byte // путь на тестовом HTTP-сервере -> содержимое
}

func newTestEnv(t *testing.T, maxFileSize int64) *testEnv {
	t.Helper()

	env := &testEnv{files: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.mu.Lock()
		data, ok := env.files[r.URL.Path]
		env.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)

	env.api = &fakeAPI{serverURL: srv.URL, files: map[string]*models.File{}}
	profiles := profile.NewService(profile.NewMemoryStore(), processor.DefaultSettings())
	proc := processor.New(30_000_000)
	svc := batch.NewService(proc, profiles, 2)
	dl := NewDownloader(env.api, srv.Client(), maxFileSize)
	env.profiles = profiles
	env.handler = New(Deps{
		API:         env.api,
		Batch:       svc,
		Profiles:    profiles,
		Downloader:  dl,
		Logger:      discardLogger(),
		Debounce:    30 * time.Millisecond,
		MaxFiles:    20,
		MaxFileSize: maxFileSize,
	})
	t.Cleanup(env.handler.Wait)
	return env
}

func (e *testEnv) addFile(fileID, path string, data []byte) {
	e.api.mu.Lock()
	e.api.files[fileID] = &models.File{FileID: fileID, FilePath: path, FileSize: int64(len(data))}
	e.api.mu.Unlock()

	e.mu.Lock()
	e.files["/"+path] = data
	e.mu.Unlock()
}

// testImage рисует нейтральное (сбалансированное по каналам) изображение с
// плавными градиентами, чтобы мягкая обработка по умолчанию проходила gate.
func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			base := 40 + (x*140)/w + (y*40)/h
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(base),
				G: uint8(base + 2),
				B: uint8(base + 4),
				A: 255,
			})
		}
	}
	return img
}

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, testImage(w, h), &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, testImage(w, h)); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func baseMessage(chatID, userID int64, msgID int, chatType models.ChatType) *models.Message {
	return &models.Message{
		ID:   msgID,
		Chat: models.Chat{ID: chatID, Type: chatType},
		From: &models.User{ID: userID},
	}
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("не дождались: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func containsAll(t *testing.T, label, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s не содержит %q:\n%s", label, want, text)
		}
	}
}

// --- сквозные сценарии ---

func TestSinglePhotoProcessedAndSummaryEdited(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("photo-small", "photos/small.jpg", testJPEG(t, 64, 48))
	big := testJPEG(t, 128, 96)
	env.addFile("photo-large", "photos/large.jpg", big)

	msg := baseMessage(100, 7, 5, models.ChatTypePrivate)
	msg.Photo = []models.PhotoSize{
		{FileID: "photo-small", Width: 160, Height: 120, FileSize: 500},
		{FileID: "photo-large", Width: 1280, Height: 960, FileSize: len(big)},
	}
	env.handler.onMediaMessage(context.Background(), nil, &models.Update{Message: msg})

	docs := env.api.sentDocs()
	if len(docs) != 1 {
		t.Fatalf("отправлено документов: %d, want 1", len(docs))
	}
	doc := docs[0]
	if doc.filename != "photo_5.png" {
		t.Errorf("имя файла = %q, want photo_5.png", doc.filename)
	}
	if doc.chatID != 100 || doc.thread != 0 {
		t.Errorf("чат/тема = %d/%d, want 100/0", doc.chatID, doc.thread)
	}
	if !bytes.HasPrefix(doc.data, pngMagic) {
		t.Errorf("файл не является PNG")
	}
	containsAll(t, "подпись", doc.caption, "photo_5.png", "128×96", "PSNR", "SSIM", "ΔE", "✓ quality gate")
	if groups := env.api.sentGroups(); len(groups) != 0 {
		t.Errorf("одиночный файл не должен отправляться медиагруппой: %d", len(groups))
	}

	msgs := env.api.sentMessages()
	if len(msgs) != 1 {
		t.Fatalf("отправлено сообщений: %d, want 1", len(msgs))
	}
	if msgs[0].chatID != 100 || msgs[0].replyTo != 5 {
		t.Errorf("прогресс: chat=%d replyTo=%d, want 100/5", msgs[0].chatID, msgs[0].replyTo)
	}
	containsAll(t, "сообщение о начале", msgs[0].text, "Принял: 1 файл", "Обрабатываю")

	edits := env.api.sentEdits()
	if len(edits) != 1 {
		t.Fatalf("обновлений сообщения: %d, want 1", len(edits))
	}
	if edits[0].messageID != 1 || edits[0].chatID != 100 {
		t.Errorf("итог обновлён не в том сообщении: %+v", edits[0])
	}
	containsAll(t, "итог", edits[0].text,
		"Готово: 1 из 1 файла",
		"Профиль: «Стандартный»",
		"Среднее: PSNR",
		"Quality gate: 1 из 1 прошли (порог PSNR ≥ 30.0 dB, SSIM ≥ 0.950)",
	)
	if env.api.actions == nil || len(env.api.actions) != 1 || env.api.actions[0] != models.ChatActionUploadDocument {
		t.Errorf("chat action = %v, want [upload_document]", env.api.actions)
	}
}

func TestAlbumWithFailuresAndDuplicateNames(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("f-a-jpg", "p/a.jpg", testJPEG(t, 128, 96))
	env.addFile("f-a-png", "p/a.png", testPNG(t, 128, 96))
	env.addFile("f-corrupt", "p/bad.png", append([]byte("\x89PNG\r\n\x1a\n"), []byte("garbage")...))
	env.addFile("f-heic", "p/photo.heic", []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"))

	items := []struct{ fileID, name string }{
		{"f-a-jpg", "a.jpg"},
		{"f-a-png", "a.png"},
		{"f-corrupt", "bad.png"},
		{"f-heic", "photo.heic"},
	}
	ctx := context.Background()
	for i, it := range items {
		msg := baseMessage(200, 8, 20+i, models.ChatTypePrivate)
		msg.MediaGroupID = "album-1"
		msg.Document = &models.Document{FileID: it.fileID, FileName: it.name, MimeType: "image/jpeg", FileSize: 1000}
		env.handler.onMediaMessage(ctx, nil, &models.Update{Message: msg})
	}
	// Пока идёт debounce, альбом ещё не обрабатывается.
	if edits := env.api.sentEdits(); len(edits) != 0 {
		t.Fatalf("итог отправлен до истечения debounce")
	}

	waitFor(t, 5*time.Second, "итоговое сообщение альбома", func() bool {
		return len(env.api.sentEdits()) == 1
	})

	groups := env.api.sentGroups()
	if len(groups) != 1 {
		t.Fatalf("отправлено медиагрупп: %d, want 1", len(groups))
	}
	group := groups[0]
	if len(group) != 2 {
		t.Fatalf("в медиагруппе %d файлов, want 2 (валидные a.jpg и a.png)", len(group))
	}
	if group[0].filename != "a.png" || group[1].filename != "a_2.png" {
		t.Errorf("имена результатов = [%s, %s], want [a.png, a_2.png]", group[0].filename, group[1].filename)
	}
	for _, d := range group {
		if d.chatID != 200 || d.thread != 0 {
			t.Errorf("чат/тема = %d/%d, want 200/0", d.chatID, d.thread)
		}
		if !bytes.HasPrefix(d.data, pngMagic) {
			t.Errorf("%s: данные не PNG", d.filename)
		}
		containsAll(t, "подпись "+d.filename, d.caption, d.filename, "✓ quality gate")
	}
	if docs := env.api.sentDocs(); len(docs) != 0 {
		t.Errorf("при успешной медиагруппе отдельные документы не шлются: %d", len(docs))
	}

	msgs := env.api.sentMessages()
	if len(msgs) != 1 {
		t.Fatalf("отправлено сообщений: %d, want 1", len(msgs))
	}
	if msgs[0].replyTo != 20 {
		t.Errorf("прогресс должен отвечать на первое сообщение альбома: replyTo=%d, want 20", msgs[0].replyTo)
	}
	containsAll(t, "сообщение о начале", msgs[0].text, "Принял: 4 файла")

	edits := env.api.sentEdits()
	containsAll(t, "итог", edits[0].text,
		"Готово: 2 из 4 файлов",
		"Профиль: «Стандартный»",
		"Quality gate: 2 из 2 прошли",
		"Не удалось:\n"+
			"• bad.png — файл повреждён или не является изображением\n"+
			"• photo.heic — формат не поддерживается",
	)
}

func TestRunBatchChunksLongBatchIntoGroupAndSingleDocument(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	items := make([]pendingItem, 11)
	for i := range items {
		fileID := fmt.Sprintf("f%d", i)
		env.addFile(fileID, fmt.Sprintf("p/%d.png", i), testPNG(t, 128, 96))
		items[i] = pendingItem{
			messageID: 100 + i,
			fileID:    fileID,
			name:      fmt.Sprintf("IMG_%02d.jpg", i+1),
		}
	}
	req := batchRequest{chatID: 300, threadID: 7, userID: 9, items: items}
	env.handler.runBatch(context.Background(), req)

	groups := env.api.sentGroups()
	if len(groups) != 1 {
		t.Fatalf("отправлено медиагрупп: %d, want 1", len(groups))
	}
	if len(groups[0]) != 10 {
		t.Fatalf("в первой медиагруппе %d файлов, want 10", len(groups[0]))
	}
	for i, d := range groups[0] {
		want := fmt.Sprintf("IMG_%02d.png", i+1)
		if d.filename != want {
			t.Errorf("group[%d].filename = %q, want %q", i, d.filename, want)
		}
		if d.thread != 7 || d.chatID != 300 {
			t.Errorf("group[%d]: чат/тема = %d/%d, want 300/7", i, d.chatID, d.thread)
		}
		containsAll(t, "подпись "+d.filename, d.caption, d.filename, "✓ quality gate")
	}

	docs := env.api.sentDocs()
	if len(docs) != 1 {
		t.Fatalf("отдельных документов: %d, want 1 (одиннадцатый файл)", len(docs))
	}
	if docs[0].filename != "IMG_11.png" || docs[0].chatID != 300 || docs[0].thread != 7 {
		t.Errorf("одиннадцатый файл: %+v", docs[0])
	}
	if !bytes.HasPrefix(docs[0].data, pngMagic) {
		t.Errorf("IMG_11.png: данные не PNG")
	}

	edits := env.api.sentEdits()
	if len(edits) != 1 {
		t.Fatalf("обновлений сообщения: %d, want 1", len(edits))
	}
	containsAll(t, "итог", edits[0].text, "Готово: 11 из 11 файлов", "Quality gate: 11 из 11 прошли")
}

func TestRunBatchFallsBackToSingleDocumentsWhenMediaGroupFails(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("f1", "p/1.png", testPNG(t, 128, 96))
	env.addFile("f2", "p/2.png", testPNG(t, 128, 96))
	env.addFile("f3", "p/3.png", testPNG(t, 128, 96))
	env.api.sendGroupFn = func(call int, p *tg.SendMediaGroupParams) error {
		return errors.New("sendMediaGroup недоступен")
	}

	req := batchRequest{chatID: 400, userID: 9, items: []pendingItem{
		{messageID: 1, fileID: "f1", name: "x.jpg"},
		{messageID: 2, fileID: "f2", name: "x.png"},
		{messageID: 3, fileID: "f3", name: "y.png"},
	}}
	env.handler.runBatch(context.Background(), req)

	if groups := env.api.sentGroups(); len(groups) != 0 {
		t.Errorf("неудачная медиагруппа не должна считаться отправленной: %d", len(groups))
	}
	docs := env.api.sentDocs()
	if len(docs) != 3 {
		t.Fatalf("отправлено документов: %d, want 3", len(docs))
	}
	for i, want := range []string{"x.png", "x_2.png", "y.png"} {
		if docs[i].filename != want {
			t.Errorf("docs[%d].filename = %q, want %q", i, docs[i].filename, want)
		}
		if !bytes.HasPrefix(docs[i].data, pngMagic) {
			t.Errorf("%s: данные не PNG", docs[i].filename)
		}
		containsAll(t, "подпись "+docs[i].filename, docs[i].caption, docs[i].filename, "✓ quality gate")
	}

	edits := env.api.sentEdits()
	if len(edits) != 1 {
		t.Fatalf("обновлений сообщения: %d, want 1", len(edits))
	}
	containsAll(t, "итог", edits[0].text, "Готово: 3 из 3 файлов", "Quality gate: 3 из 3 прошли")
	if strings.Contains(edits[0].text, "Не удалось") {
		t.Errorf("все файлы доставлены, а в итоге есть ошибки:\n%s", edits[0].text)
	}
}

func TestRunBatchDeliveryFailureCountsAsFailed(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("f1", "p/1.png", testPNG(t, 128, 96))
	env.addFile("f2", "p/2.png", testPNG(t, 128, 96))
	env.api.sendGroupFn = func(call int, p *tg.SendMediaGroupParams) error {
		return errors.New("sendMediaGroup недоступен")
	}
	env.api.sendDocumentFn = func(call int, p *tg.SendDocumentParams) error {
		upload, _ := p.Document.(*models.InputFileUpload)
		if upload != nil && upload.Filename == "y.png" {
			return errors.New("upload failed")
		}
		return nil
	}

	req := batchRequest{chatID: 401, userID: 9, items: []pendingItem{
		{messageID: 1, fileID: "f1", name: "x.jpg"},
		{messageID: 2, fileID: "f2", name: "y.jpg"},
	}}
	env.handler.runBatch(context.Background(), req)

	docs := env.api.sentDocs()
	if len(docs) != 1 || docs[0].filename != "x.png" {
		t.Fatalf("доставленные документы = %+v, want только x.png", docs)
	}
	edits := env.api.sentEdits()
	if len(edits) != 1 {
		t.Fatalf("обновлений сообщения: %d, want 1", len(edits))
	}
	containsAll(t, "итог", edits[0].text,
		"Готово: 1 из 2 файлов",
		"Quality gate: 1 из 1 прошли",
		"Не удалось:\n• y.png — не удалось отправить файл в чат",
	)
}

func TestRunBatchSendsNewSummaryWhenProgressMessageFailed(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("f1", "p/1.png", testPNG(t, 128, 96))
	env.api.sendMessageFn = func(call int, p *tg.SendMessageParams) error {
		if call == 1 {
			return errors.New("sendMessage недоступен")
		}
		return nil
	}

	req := batchRequest{chatID: 402, userID: 9, items: []pendingItem{
		{messageID: 77, fileID: "f1", name: "one.png"},
	}}
	env.handler.runBatch(context.Background(), req)

	if edits := env.api.sentEdits(); len(edits) != 0 {
		t.Errorf("без сообщения о начале нечего обновлять, а получено %d обновлений", len(edits))
	}
	msgs := env.api.sentMessages()
	if len(msgs) != 1 {
		t.Fatalf("отправлено сообщений: %d, want 1 (итог новым сообщением)", len(msgs))
	}
	if msgs[0].chatID != 402 || msgs[0].replyTo != 77 {
		t.Errorf("итог: chat=%d replyTo=%d, want 402/77", msgs[0].chatID, msgs[0].replyTo)
	}
	containsAll(t, "итог", msgs[0].text, "Готово: 1 из 1 файла", "Профиль: «Стандартный»")
	if docs := env.api.sentDocs(); len(docs) != 1 || docs[0].filename != "one.png" {
		t.Errorf("документы = %+v, want one.png", docs)
	}
}

func TestRunBatchSendsNewSummaryWhenEditFailed(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	env.addFile("f1", "p/1.png", testPNG(t, 128, 96))
	env.api.editFn = func(call int, p *tg.EditMessageTextParams) error {
		return errors.New("editMessageText недоступен")
	}

	req := batchRequest{chatID: 403, userID: 9, items: []pendingItem{
		{messageID: 78, fileID: "f1", name: "one.png"},
	}}
	env.handler.runBatch(context.Background(), req)

	if edits := env.api.sentEdits(); len(edits) != 0 {
		t.Errorf("неудачное обновление не должно считаться успешным: %+v", edits)
	}
	msgs := env.api.sentMessages()
	if len(msgs) != 2 {
		t.Fatalf("отправлено сообщений: %d, want 2 (прогресс + итог новым сообщением)", len(msgs))
	}
	containsAll(t, "прогресс", msgs[0].text, "Принял: 1 файл")
	if msgs[1].replyTo != 78 {
		t.Errorf("итог должен отвечать на сообщение 78, replyTo=%d", msgs[1].replyTo)
	}
	containsAll(t, "итог", msgs[1].text, "Готово: 1 из 1 файла")
}

func TestRunBatchDownloadErrors(t *testing.T) {
	const maxSize = 1 << 20
	env := newTestEnv(t, maxSize)

	env.api.mu.Lock()
	env.api.files["big"] = &models.File{FileID: "big", FilePath: "p/big.jpg", FileSize: maxSize + 1}
	env.api.files["gone"] = &models.File{FileID: "gone", FilePath: "p/gone.jpg", FileSize: 100}
	env.api.mu.Unlock()
	env.addFile("empty", "p/empty.jpg", nil)
	env.addFile("ok", "p/ok.png", testPNG(t, 128, 96))

	req := batchRequest{chatID: 404, userID: 9, items: []pendingItem{
		{messageID: 1, fileID: "big", name: "big.jpg"},
		{messageID: 2, fileID: "empty", name: "empty.jpg"},
		{messageID: 3, fileID: "gone", name: "gone.jpg"},
		{messageID: 4, fileID: "unknown", name: "unknown.jpg"},
		{messageID: 5, fileID: "ok", name: "ok.png"},
	}}
	env.handler.runBatch(context.Background(), req)

	docs := env.api.sentDocs()
	if len(docs) != 1 || docs[0].filename != "ok.png" {
		t.Fatalf("документы = %+v, want только ok.png", docs)
	}
	edits := env.api.sentEdits()
	if len(edits) != 1 {
		t.Fatalf("обновлений сообщения: %d, want 1", len(edits))
	}
	containsAll(t, "итог", edits[0].text,
		"Готово: 1 из 5 файлов",
		"Quality gate: 1 из 1 прошли",
		"Не удалось:\n"+
			"• big.jpg — файл больше лимита 1 МБ\n"+
			"• empty.jpg — пустой файл\n"+
			"• gone.jpg — не удалось скачать файл из Telegram\n"+
			"• unknown.jpg — не удалось скачать файл из Telegram",
	)
}

// --- команды и текстовые сообщения ---

func TestCommandsStartHelpProfile(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	ctx := context.Background()

	start := baseMessage(10, 5, 1, models.ChatTypePrivate)
	start.Text = "/start landing_hero"
	env.handler.onStart(ctx, nil, &models.Update{Message: start})

	help := baseMessage(10, 5, 2, models.ChatTypePrivate)
	help.Text = "/help"
	env.handler.onHelp(ctx, nil, &models.Update{Message: help})

	if _, err := env.profiles.Create(ctx, 5, "Портреты", processor.DefaultSettings()); err != nil {
		t.Fatalf("Create: %v", err)
	}
	prof := baseMessage(10, 5, 3, models.ChatTypePrivate)
	prof.Text = "/profile"
	env.handler.onProfile(ctx, nil, &models.Update{Message: prof})

	msgs := env.api.sentMessages()
	if len(msgs) != 3 {
		t.Fatalf("отправлено сообщений: %d, want 3", len(msgs))
	}
	if msgs[0].chatID != 10 || msgs[0].replyTo != 1 {
		t.Errorf("/start: chat=%d replyTo=%d, want 10/1", msgs[0].chatID, msgs[0].replyTo)
	}
	containsAll(t, "/start", msgs[0].text,
		"PhotoQualy",
		"PSNR, SSIM и ΔE",
		"до 20 файлов за раз",
		"JPG, PNG, WebP, TIFF, BMP, GIF",
		"до 20 МБ",
		"/help",
		"/profile",
	)
	if msgs[1].replyTo != 2 {
		t.Errorf("/help: replyTo=%d, want 2", msgs[1].replyTo)
	}
	containsAll(t, "/help", msgs[1].text,
		"Как это работает",
		"умное кадрирование по третям",
		"обрезка до 25%",
		"уменьшение до 4096 px по длинной стороне",
		"маленькие фото не увеличиваются",
		"PSNR ≥ 30.0 dB, SSIM ≥ 0.950",
		"до 20 файлов",
		"JPG, PNG, WebP, TIFF, BMP, GIF",
		"/profile",
	)
	if msgs[2].replyTo != 3 {
		t.Errorf("/profile: replyTo=%d, want 3", msgs[2].replyTo)
	}
	containsAll(t, "/profile", msgs[2].text,
		"«Стандартный» (активный)",
		"Шагов цепочки включено: 4 из 4",
		"• Кадрирование: умное по третям, пропорции исходника, обрезка до 25%",
		"• Размер: длинная сторона до 4096 px, без увеличения",
		"Порог качества: PSNR ≥ 30.0 dB, SSIM ≥ 0.950",
		"Профилей у пользователя: 2",
	)
}

func TestUnsupportedDocumentRepliesOnlyInPrivateChat(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	ctx := context.Background()

	private := baseMessage(10, 5, 1, models.ChatTypePrivate)
	private.Document = &models.Document{FileID: "d1", FileName: "report.pdf", MimeType: "application/pdf", FileSize: 1024}
	env.handler.onMediaMessage(ctx, nil, &models.Update{Message: private})

	group := baseMessage(-100, 5, 2, models.ChatTypeSupergroup)
	group.Document = &models.Document{FileID: "d2", FileName: "report.pdf", MimeType: "application/pdf", FileSize: 1024}
	env.handler.onMediaMessage(ctx, nil, &models.Update{Message: group})

	msgs := env.api.sentMessages()
	if len(msgs) != 1 {
		t.Fatalf("отправлено сообщений: %d, want 1 (только в личке)", len(msgs))
	}
	if msgs[0].chatID != 10 || msgs[0].replyTo != 1 {
		t.Errorf("ответ: chat=%d replyTo=%d, want 10/1", msgs[0].chatID, msgs[0].replyTo)
	}
	containsAll(t, "подсказка", msgs[0].text, "не похож на изображение", "JPG, PNG, WebP, TIFF, BMP или GIF", "до 20 МБ", "до 20 файлов")
	if edits := env.api.sentEdits(); len(edits) != 0 {
		t.Errorf("PDF не должен запускать обработку, а итог отправлен: %+v", edits)
	}
}

func TestOtherMessagesInPrivateChat(t *testing.T) {
	env := newTestEnv(t, 20<<20)
	ctx := context.Background()

	hello := baseMessage(10, 5, 1, models.ChatTypePrivate)
	hello.Text = "привет"
	env.handler.onOtherMessage(ctx, nil, &models.Update{Message: hello})

	unknown := baseMessage(10, 5, 2, models.ChatTypePrivate)
	unknown.Text = " /unknown"
	env.handler.onOtherMessage(ctx, nil, &models.Update{Message: unknown})

	msgs := env.api.sentMessages()
	if len(msgs) != 2 {
		t.Fatalf("отправлено сообщений: %d, want 2", len(msgs))
	}
	if msgs[0].replyTo != 1 {
		t.Errorf("подсказка: replyTo=%d, want 1", msgs[0].replyTo)
	}
	containsAll(t, "подсказка", msgs[0].text, "Пришли изображение или альбом", "/help")
	if msgs[1].replyTo != 2 {
		t.Errorf("неизвестная команда: replyTo=%d, want 2", msgs[1].replyTo)
	}
	containsAll(t, "неизвестная команда", msgs[1].text, "Неизвестная команда", "/start, /help, /profile")
}

// --- чистые вспомогательные функции ---

func TestMessagePredicates(t *testing.T) {
	if isMediaMessage(&models.Update{}) || isOtherMessage(&models.Update{}) {
		t.Errorf("обновление без сообщения не должно матчиться")
	}
	if isMediaMessage(&models.Update{Message: &models.Message{}}) {
		t.Errorf("сообщение без вложений не является медиа")
	}
	if !isMediaMessage(&models.Update{Message: &models.Message{Photo: []models.PhotoSize{{FileID: "x"}}}}) {
		t.Errorf("сообщение с фото должно матчиться как медиа")
	}
	if !isMediaMessage(&models.Update{Message: &models.Message{Document: &models.Document{FileID: "x"}}}) {
		t.Errorf("сообщение с документом должно матчиться как медиа")
	}
	if isOtherMessage(&models.Update{Message: &models.Message{Chat: models.Chat{Type: models.ChatTypeGroup}}}) {
		t.Errorf("сообщения группы не должны попадать в обработчик прочих сообщений")
	}
	if !isOtherMessage(&models.Update{Message: &models.Message{Chat: models.Chat{Type: models.ChatTypePrivate}}}) {
		t.Errorf("личные сообщения должны попадать в обработчик прочих сообщений")
	}
}

func TestExtractMediaItem(t *testing.T) {
	photoMsg := &models.Message{
		ID: 42,
		Photo: []models.PhotoSize{
			{FileID: "s", Width: 100, Height: 100, FileSize: 10},
			{FileID: "l", Width: 400, Height: 300, FileSize: 111},
			{FileID: "m", Width: 200, Height: 200, FileSize: 50},
		},
	}
	got, ok := extractMediaItem(photoMsg)
	if !ok {
		t.Fatalf("фото: expected ok")
	}
	if got.fileID != "l" || got.name != "photo_42.jpg" || got.messageID != 42 || got.size != 111 {
		t.Errorf("фото: %+v", got)
	}

	docMsg := &models.Message{
		ID:       7,
		Document: &models.Document{FileID: "d", FileName: "  scan.tiff  ", FileSize: 55},
	}
	got, ok = extractMediaItem(docMsg)
	if !ok {
		t.Fatalf("документ: expected ok")
	}
	if got.fileID != "d" || got.name != "scan.tiff" || got.messageID != 7 || got.size != 55 {
		t.Errorf("документ: %+v", got)
	}

	noName := &models.Message{ID: 9, Document: &models.Document{FileID: "d2"}}
	got, ok = extractMediaItem(noName)
	if !ok || got.name != "document_9" {
		t.Errorf("документ без имени: ok=%v, %+v", ok, got)
	}

	if _, ok := extractMediaItem(&models.Message{ID: 1}); ok {
		t.Errorf("пустое сообщение: expected !ok")
	}
	if _, ok := extractMediaItem(&models.Message{ID: 1, Photo: []models.PhotoSize{{Width: 10, Height: 10}}}); ok {
		t.Errorf("фото без file_id: expected !ok")
	}
}

func TestIsImageDocument(t *testing.T) {
	cases := []struct {
		name     string
		mime     string
		fileName string
		want     bool
	}{
		{"jpeg mime", "image/jpeg", "x.bin", true},
		{"mime with params", "image/jpeg; charset=binary", "x.jpg", true},
		{"octet-stream png", "application/octet-stream", "photo.PNG", true},
		{"empty mime heic", "", "IMG.HEIC", true},
		{"octet-stream tiff", "application/octet-stream", "scan.tiff", true},
		{"pdf", "application/pdf", "doc.pdf", false},
		{"video with jpg name", "video/mp4", "fake.jpg", false},
		{"text without ext", "text/plain", "notes", false},
		{"empty mime txt", "", "notes.txt", false},
		{"empty mime no ext", "", "noext", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := &models.Document{MimeType: tc.mime, FileName: tc.fileName}
			if got := isImageDocument(doc); got != tc.want {
				t.Errorf("isImageDocument(%q, %q) = %v, want %v", tc.mime, tc.fileName, got, tc.want)
			}
		})
	}
}

// --- загрузчик и повторы ---

func TestDownloaderLimitWithoutContentLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write(bytes.Repeat([]byte("a"), 64))
		if flusher != nil {
			flusher.Flush() // отключает автоматический Content-Length
		}
		_, _ = w.Write(bytes.Repeat([]byte("b"), 64))
	}))
	defer srv.Close()

	api := &fakeAPI{serverURL: srv.URL, files: map[string]*models.File{
		"f": {FileID: "f", FilePath: "stream", FileSize: 0},
	}}
	dl := NewDownloader(api, srv.Client(), 100)
	_, err := dl.Download(context.Background(), "f")
	if !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("ожидалась ErrFileTooLarge, получено %v", err)
	}
}

func TestRetryStopsOnRegularError(t *testing.T) {
	calls := 0
	boom := errors.New("boom")
	err := retry(context.Background(), discardLogger(), "test", func() error {
		calls++
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want boom", err)
	}
	if calls != 1 {
		t.Errorf("обычная ошибка не должна повторяться: вызовов %d", calls)
	}
}

func TestRetryStopsOnCanceledContextDuringRateLimit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := retry(ctx, discardLogger(), "test", func() error {
		calls++
		return &tg.TooManyRequestsError{Message: "Too Many Requests", RetryAfter: 5}
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if calls != 1 {
		t.Errorf("вызовов %d, want 1", calls)
	}
}

func TestRetrySucceedsAfterRateLimit(t *testing.T) {
	calls := 0
	start := time.Now()
	err := retry(context.Background(), discardLogger(), "test", func() error {
		calls++
		if calls == 1 {
			return &tg.TooManyRequestsError{Message: "Too Many Requests", RetryAfter: 0}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if calls != 2 {
		t.Errorf("вызовов %d, want 2", calls)
	}
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Errorf("повтор после 429 прошёл слишком быстро: %s", elapsed)
	}
}
