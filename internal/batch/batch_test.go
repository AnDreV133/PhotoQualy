package batch

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
	"github.com/photoqualy/photoqualy/internal/quality"
)

// fakeProcessor имитирует движок обработки для проверки оркестрации.
type fakeProcessor struct {
	mu       sync.Mutex
	settings []processor.Settings
	delay    time.Duration
	current  int32
	maxConc  int32
	failOn   string
}

func (f *fakeProcessor) Process(ctx context.Context, data []byte, settings processor.Settings) (processor.Result, error) {
	cur := atomic.AddInt32(&f.current, 1)
	for {
		max := atomic.LoadInt32(&f.maxConc)
		if cur <= max || atomic.CompareAndSwapInt32(&f.maxConc, max, cur) {
			break
		}
	}
	defer atomic.AddInt32(&f.current, -1)

	f.mu.Lock()
	f.settings = append(f.settings, settings)
	f.mu.Unlock()

	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return processor.Result{}, ctx.Err()
		}
	}
	if f.failOn != "" && string(data) == f.failOn {
		return processor.Result{}, processor.ErrCorruptImage
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	img.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	return processor.Result{
		Image:    img,
		Width:    4,
		Height:   3,
		Metrics:  quality.Metrics{PSNR: 35, SSIM: 0.98, DeltaE: 1.5},
		Gate:     processor.Gate{Passed: true},
		Duration: 10 * time.Millisecond,
	}, nil
}

func newTestService(t *testing.T, proc Processor, workers int) (*Service, *profile.Service) {
	t.Helper()
	profiles := profile.NewService(profile.NewMemoryStore(), processor.DefaultSettings())
	return NewService(proc, profiles, workers), profiles
}

func TestRunPreservesOrderAndNames(t *testing.T) {
	fp := &fakeProcessor{delay: 5 * time.Millisecond}
	svc, _ := newTestService(t, fp, 3)

	inputs := []Input{
		{Name: "IMG_1.jpg", Data: []byte("a")},
		{Name: "photo.JPG", Data: []byte("b")},
		{Name: "photo.png", Data: []byte("c")},
		{Name: "catalog/photo.jpg", Data: []byte("d")},
	}
	res, err := svc.Run(context.Background(), 1, inputs)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantNames := []string{"IMG_1.png", "photo.png", "photo_2.png", "photo_3.png"}
	for i, it := range res.Items {
		if !it.OK() {
			t.Fatalf("item %d не обработан: %v", i, it.Err)
		}
		if it.InputName != inputs[i].Name {
			t.Errorf("item %d: InputName = %q, want %q", i, it.InputName, inputs[i].Name)
		}
		if it.OutputName != wantNames[i] {
			t.Errorf("item %d: OutputName = %q, want %q", i, it.OutputName, wantNames[i])
		}
	}
	// Результат — валидный PNG.
	if _, err := png.Decode(bytes.NewReader(res.Items[0].Data)); err != nil {
		t.Errorf("результат не декодируется как PNG: %v", err)
	}
	if res.Profile.ID != profile.DefaultID {
		t.Errorf("Profile.ID = %q", res.Profile.ID)
	}
}

func TestRunUsesActiveProfileSettings(t *testing.T) {
	fp := &fakeProcessor{}
	svc, profiles := newTestService(t, fp, 1)
	ctx := context.Background()

	if _, err := profiles.Active(ctx, 10); err != nil {
		t.Fatal(err)
	}
	custom := processor.DefaultSettings()
	custom.Sharpen.Amount = 0.8
	p, err := profiles.Create(ctx, 10, "Резкий", custom)
	if err != nil {
		t.Fatal(err)
	}
	if err := profiles.SetActive(ctx, 10, p.ID); err != nil {
		t.Fatal(err)
	}

	res, err := svc.Run(ctx, 10, []Input{{Name: "a.jpg", Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Profile.ID != p.ID {
		t.Errorf("использован профиль %q, want %q", res.Profile.ID, p.ID)
	}
	if len(fp.settings) != 1 || fp.settings[0].Sharpen.Amount != 0.8 {
		t.Errorf("настройки процессора: %+v", fp.settings)
	}
}

func TestRunIsolatesItemErrors(t *testing.T) {
	fp := &fakeProcessor{failOn: "bad"}
	svc, _ := newTestService(t, fp, 2)

	res, err := svc.Run(context.Background(), 1, []Input{
		{Name: "ok1.jpg", Data: []byte("good1")},
		{Name: "bad.jpg", Data: []byte("bad")},
		{Name: "ok2.jpg", Data: []byte("good2")},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Items[0].OK() || res.Items[1].OK() || !res.Items[2].OK() {
		t.Fatalf("неожиданные статусы: %+v", []bool{res.Items[0].OK(), res.Items[1].OK(), res.Items[2].OK()})
	}
	if !errors.Is(res.Items[1].Err, processor.ErrCorruptImage) {
		t.Errorf("Err = %v, want ErrCorruptImage", res.Items[1].Err)
	}
	if res.Items[1].OutputName != "bad.png" {
		t.Errorf("OutputName у ошибки = %q", res.Items[1].OutputName)
	}

	sum := res.Summarize()
	if sum.Total != 3 || sum.Succeeded != 2 || sum.Failed != 1 || sum.GatePassed != 2 {
		t.Errorf("Summary = %+v", sum)
	}
	if sum.AvgPSNR != 35 || sum.AvgSSIM != 0.98 || sum.AvgDeltaE != 1.5 {
		t.Errorf("средние метрики = %+v", sum)
	}
	if sum.AverageTime != 10*time.Millisecond {
		t.Errorf("AverageTime = %s", sum.AverageTime)
	}
}

func TestRunLimitsConcurrency(t *testing.T) {
	fp := &fakeProcessor{delay: 15 * time.Millisecond}
	svc, _ := newTestService(t, fp, 2)

	inputs := make([]Input, 8)
	for i := range inputs {
		inputs[i] = Input{Name: "f.jpg", Data: []byte("x")}
	}
	if _, err := svc.Run(context.Background(), 1, inputs); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := atomic.LoadInt32(&fp.maxConc); got > 2 {
		t.Errorf("параллельных обработок = %d, лимит 2", got)
	}
	if got := atomic.LoadInt32(&fp.maxConc); got < 2 {
		t.Errorf("обработки не распараллелились: max = %d", got)
	}
}

func TestRunCanceledContext(t *testing.T) {
	fp := &fakeProcessor{delay: time.Second}
	svc, profiles := newTestService(t, fp, 1)
	ctx := context.Background()
	if _, err := profiles.Active(ctx, 1); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(ctx)
	cancel()
	res, err := svc.Run(ctx, 1, []Input{{Name: "a.jpg", Data: []byte("x")}})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Items[0].OK() || !errors.Is(res.Items[0].Err, context.Canceled) {
		t.Errorf("ожидалась отмена: %+v", res.Items[0])
	}
}

func TestOutputNames(t *testing.T) {
	inputs := []Input{
		{Name: ""},
		{Name: "C:\\photos\\Отпуск 2026.JPEG"},
		{Name: "a/b/c.png"},
		{Name: "C:\\photos\\Отпуск 2026.JPEG"},
		{Name: "weird<>:\"|?*name.jpg"},
		{Name: "....jpg"},
		{Name: "line\nbreak.jpg"},
	}
	got := OutputNames(inputs)
	want := []string{
		"image.png",
		"Отпуск 2026.png",
		"c.png",
		"Отпуск 2026_2.png",
		"weird_______name.png",
		"image_2.png",
		"linebreak.png",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("OutputNames[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestOutputNamesLongStem(t *testing.T) {
	long := make([]byte, 150)
	for i := range long {
		long[i] = 'a'
	}
	names := OutputNames([]Input{{Name: string(long) + ".jpg"}})
	stem := names[0][:len(names[0])-len(".png")]
	if n := len([]rune(stem)); n != 100 {
		t.Errorf("длина основы = %d, want 100", n)
	}
}

func TestRealProcessorIntegration(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 32, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 32; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 8), G: uint8(y * 10), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}

	svc, _ := newTestService(t, processor.New(0), 2)
	res, err := svc.Run(context.Background(), 55, []Input{
		{Name: "gradient.png", Data: buf.Bytes()},
		{Name: "broken.jpg", Data: []byte("broken")},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !res.Items[0].OK() {
		t.Fatalf("валидный файл не обработан: %v", res.Items[0].Err)
	}
	img, err := png.Decode(bytes.NewReader(res.Items[0].Data))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	if img.Bounds().Dx() != 32 || img.Bounds().Dy() != 24 {
		t.Errorf("размер результата = %v", img.Bounds())
	}
	if res.Items[1].OK() {
		t.Error("битый файл не должен считаться успешным")
	}
}
