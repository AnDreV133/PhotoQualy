package processor

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand"
	"testing"

	"github.com/photoqualy/photoqualy/internal/quality"
)

func qualityMetrics(psnr, ssim float64) quality.Metrics {
	return quality.Metrics{PSNR: psnr, SSIM: ssim}
}

// insertEXIFOrientation вставляет APP1/EXIF сегмент с тегом Orientation сразу
// после SOI-маркера JPEG.
func insertEXIFOrientation(t *testing.T, jpegData []byte, order binary.ByteOrder, orientation int) []byte {
	t.Helper()
	tiff := make([]byte, 8+2+12+4)
	if order == binary.LittleEndian {
		copy(tiff[0:2], "II")
	} else {
		copy(tiff[0:2], "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8)
	order.PutUint16(tiff[8:10], 1)
	order.PutUint16(tiff[10:12], 0x0112)
	order.PutUint16(tiff[12:14], 3)
	order.PutUint32(tiff[14:18], 1)
	order.PutUint16(tiff[18:20], uint16(orientation))
	order.PutUint32(tiff[20:24], 0)

	payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := len(payload) + 2
	seg := []byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen)}
	seg = append(seg, payload...)

	out := make([]byte, 0, len(jpegData)+len(seg))
	out = append(out, jpegData[:2]...)
	out = append(out, seg...)
	out = append(out, jpegData[2:]...)
	return out
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image, quality int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func gradientImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8(40 + x*180/max(w-1, 1))
			img.Pix[i+1] = uint8(60 + y*150/max(h-1, 1))
			img.Pix[i+2] = uint8(80 + (x+y)*100/max(w+h-2, 1))
			img.Pix[i+3] = 255
		}
	}
	return img
}

func TestProcessBasicAndDeterministic(t *testing.T) {
	p := New(0)
	data := encodePNG(t, gradientImage(64, 48))
	settings := DefaultSettings()

	r1, err := p.Process(context.Background(), data, settings)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if r1.Width != 64 || r1.Height != 48 {
		t.Fatalf("размер = %dx%d", r1.Width, r1.Height)
	}
	if r1.Metrics.SSIM <= 0 || r1.Metrics.SSIM > 1 {
		t.Errorf("SSIM = %v", r1.Metrics.SSIM)
	}

	r2, err := p.Process(context.Background(), data, settings)
	if err != nil {
		t.Fatalf("Process (повтор): %v", err)
	}
	out1, err := EncodePNG(r1.Image)
	if err != nil {
		t.Fatalf("EncodePNG: %v", err)
	}
	out2, err := EncodePNG(r2.Image)
	if err != nil {
		t.Fatalf("EncodePNG: %v", err)
	}
	if !bytes.Equal(out1, out2) {
		t.Error("результат обработки не детерминирован")
	}
	if r1.Metrics != r2.Metrics {
		t.Errorf("метрики различаются: %+v vs %+v", r1.Metrics, r2.Metrics)
	}
}

func TestProcessPreservesAlpha(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 15), G: uint8(y * 15), B: 128, A: uint8(0x40 + x)})
		}
	}
	r, err := New(0).Process(context.Background(), encodePNG(t, src), DefaultSettings())
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			if got, want := r.Image.NRGBAAt(x, y).A, src.NRGBAAt(x, y).A; got != want {
				t.Fatalf("alpha(%d,%d) = %d, want %d", x, y, got, want)
			}
		}
	}
}

func TestProcessSupportedInputFormats(t *testing.T) {
	src := gradientImage(32, 24)

	inputs := map[string][]byte{
		"png":  encodePNG(t, src),
		"jpeg": encodeJPEG(t, src, 90),
	}
	for name, data := range inputs {
		res, err := New(0).Process(context.Background(), data, DefaultSettings())
		if err != nil {
			t.Errorf("%s: Process: %v", name, err)
			continue
		}
		if res.Width != 32 || res.Height != 24 {
			t.Errorf("%s: размер = %dx%d", name, res.Width, res.Height)
		}
	}
}

func TestProcessErrors(t *testing.T) {
	p := New(100)
	big := encodePNG(t, gradientImage(20, 20))
	if _, err := p.Process(context.Background(), big, DefaultSettings()); !errors.Is(err, ErrTooLarge) {
		t.Errorf("ожидалась ErrTooLarge, получено %v", err)
	}

	if _, err := p.Process(context.Background(), []byte("not an image"), DefaultSettings()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("ожидалась ErrUnsupportedFormat, получено %v", err)
	}

	heic := append([]byte{0, 0, 0, 24}, []byte("ftypheic")...)
	if _, err := p.Process(context.Background(), heic, DefaultSettings()); !errors.Is(err, ErrUnsupportedFormat) {
		t.Errorf("HEIC: ожидалась ErrUnsupportedFormat, получено %v", err)
	}

	corrupt := encodePNG(t, gradientImage(10, 10))
	corrupt = corrupt[:len(corrupt)/2]
	if _, err := p.Process(context.Background(), corrupt, DefaultSettings()); err == nil {
		t.Error("ожидалась ошибка для повреждённого PNG")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(0).Process(ctx, encodePNG(t, gradientImage(8, 8)), DefaultSettings()); !errors.Is(err, context.Canceled) {
		t.Errorf("ожидалась context.Canceled, получено %v", err)
	}
}

func TestProcessSmallSizes(t *testing.T) {
	// Проверка крайних случаев для всех шагов, включая кольцевой буфер sharpen.
	for _, size := range [][2]int{{1, 1}, {1, 7}, {7, 1}, {2, 3}, {3, 3}, {4, 4}, {5, 6}} {
		data := encodePNG(t, gradientImage(size[0], size[1]))
		res, err := New(0).Process(context.Background(), data, DefaultSettings())
		if err != nil {
			t.Errorf("%v: Process: %v", size, err)
			continue
		}
		if res.Width != size[0] || res.Height != size[1] {
			t.Errorf("%v: размер = %dx%d", size, res.Width, res.Height)
		}
	}
}

func TestProcessDisabledSteps(t *testing.T) {
	data := encodePNG(t, gradientImage(24, 18))
	s := Settings{
		Color:   ColorSettings{Saturation: 1, Contrast: 1},
		Quality: QualitySettings{MinPSNR: 30, MinSSIM: 0.95},
	}
	res, err := New(0).Process(context.Background(), data, s)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	for y := 0; y < 18; y++ {
		for x := 0; x < 24; x++ {
			r, g, b, a := decoded.At(x, y).RGBA()
			got := res.Image.NRGBAAt(x, y)
			if got.R != uint8(r>>8) || got.G != uint8(g>>8) || got.B != uint8(b>>8) || got.A != uint8(a>>8) {
				t.Fatalf("пиксель (%d,%d) изменился при отключённых шагах", x, y)
			}
		}
	}
	if !res.Gate.Passed {
		t.Errorf("gate должен пройти для неизменённого изображения: %+v", res.Gate)
	}
}

func TestGateEvaluation(t *testing.T) {
	gate := evaluateGate(qualityMetrics(35, 0.98), QualitySettings{MinPSNR: 30, MinSSIM: 0.95})
	if !gate.Passed || len(gate.Failed) != 0 {
		t.Errorf("gate = %+v, want passed", gate)
	}
	gate = evaluateGate(qualityMetrics(25, 0.90), QualitySettings{MinPSNR: 30, MinSSIM: 0.95})
	if gate.Passed || len(gate.Failed) != 2 {
		t.Errorf("gate = %+v, want PSNR+SSIM failed", gate)
	}
	gate = evaluateGate(qualityMetrics(35, 0.90), QualitySettings{MinPSNR: 30, MinSSIM: 0.95})
	if gate.Passed || len(gate.Failed) != 1 || gate.Failed[0] != "SSIM" {
		t.Errorf("gate = %+v, want SSIM failed", gate)
	}
}

func TestSettingsValidateAndClamp(t *testing.T) {
	if err := DefaultSettings().Validate(); err != nil {
		t.Errorf("DefaultSettings().Validate() = %v", err)
	}
	bad := DefaultSettings()
	bad.Color.Saturation = 5
	if err := bad.Validate(); err == nil {
		t.Error("ожидалась ошибка валидации saturation=5")
	}
	if got := bad.Clamp().Color.Saturation; got != 2 {
		t.Errorf("Clamp saturation = %v, want 2", got)
	}
}

func TestGeometrySettingsValidateAndClamp(t *testing.T) {
	def := DefaultSettings()
	if !def.Crop.Enabled || def.Crop.Aspect != CropAspectOriginal || def.Crop.Rule != CropRuleAuto || def.Crop.MaxTrim != DefaultCropMaxTrim {
		t.Errorf("кроп по умолчанию = %+v", def.Crop)
	}
	if !def.Resize.Enabled || def.Resize.MaxSide != DefaultResizeMaxSide {
		t.Errorf("ресайз по умолчанию = %+v", def.Resize)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultSettings().Validate() = %v", err)
	}

	invalid := map[string]func(*Settings){
		"неизвестный формат":     func(s *Settings) { s.Crop.Aspect = "7:3" },
		"пустой формат":          func(s *Settings) { s.Crop.Aspect = "" },
		"неизвестное правило":    func(s *Settings) { s.Crop.Rule = "diagonal" },
		"max_trim меньше 0":      func(s *Settings) { s.Crop.MaxTrim = -0.01 },
		"max_trim больше 0.5":    func(s *Settings) { s.Crop.MaxTrim = 0.51 },
		"max_side слишком мал":   func(s *Settings) { s.Resize.MaxSide = MinResizeSide - 1 },
		"max_side слишком велик": func(s *Settings) { s.Resize.MaxSide = MaxResizeSide + 1 },
		"max_side обязателен":    func(s *Settings) { s.Resize.MaxSide = 0 },
	}
	for name, mutate := range invalid {
		t.Run(name, func(t *testing.T) {
			s := DefaultSettings()
			mutate(&s)
			if err := s.Validate(); err == nil {
				t.Errorf("ожидалась ошибка валидации для %+v", s.Crop)
			}
		})
	}

	// Выключенный ресайз без max_side допустим.
	s := DefaultSettings()
	s.Resize = ResizeSettings{Enabled: false}
	if err := s.Validate(); err != nil {
		t.Errorf("выключенный ресайз без max_side: %v", err)
	}

	// Clamp заполняет пустые значения старых профилей и ограничивает диапазоны.
	empty := Settings{}
	got := empty.Clamp()
	if got.Crop.Aspect != CropAspectOriginal || got.Crop.Rule != CropRuleAuto || got.Resize.MaxSide != DefaultResizeMaxSide {
		t.Errorf("Clamp пустой геометрии = %+v / %+v", got.Crop, got.Resize)
	}
	if got.Crop.Enabled || got.Resize.Enabled {
		t.Errorf("Clamp не должен включать геометрию: %+v / %+v", got.Crop, got.Resize)
	}
	over := DefaultSettings()
	over.Crop.MaxTrim = 0.9
	over.Resize.MaxSide = MaxResizeSide + 10
	got = over.Clamp()
	if got.Crop.MaxTrim != MaxCropTrim {
		t.Errorf("Clamp max_trim = %v, want %v", got.Crop.MaxTrim, MaxCropTrim)
	}
	if got.Resize.MaxSide != MaxResizeSide {
		t.Errorf("Clamp max_side = %d, want %d", got.Resize.MaxSide, MaxResizeSide)
	}
}

func TestSettingsJSONFallbackToDefaults(t *testing.T) {
	def := DefaultSettings()

	var partial Settings
	data := []byte(`{"crop":{"enabled":false,"aspect":"16:9"},"denoise":{"enabled":false,"strength":0.7}}`)
	if err := json.Unmarshal(data, &partial); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if partial.Crop.Enabled || partial.Crop.Aspect != CropAspect16x9 {
		t.Errorf("явные поля crop потеряны: %+v", partial.Crop)
	}
	if partial.Crop.Rule != def.Crop.Rule || partial.Crop.MaxTrim != def.Crop.MaxTrim {
		t.Errorf("незаданные поля crop = %+v, want defaults %+v", partial.Crop, def.Crop)
	}
	if partial.Denoise.Enabled || partial.Denoise.Strength != 0.7 || partial.Denoise.Range != def.Denoise.Range {
		t.Errorf("denoise = %+v, want enabled=false, strength=0.7, range из defaults", partial.Denoise)
	}
	if partial.Normalize != def.Normalize || partial.Color != def.Color || partial.Sharpen != def.Sharpen ||
		partial.Resize != def.Resize || partial.Quality != def.Quality {
		t.Errorf("незаданные секции не заполнены defaults: %+v", partial)
	}

	var empty Settings
	if err := json.Unmarshal([]byte(`{}`), &empty); err != nil {
		t.Fatalf("Unmarshal {}: %v", err)
	}
	if empty != def {
		t.Errorf("{} → %+v, want defaults %+v", empty, def)
	}
	if err := json.Unmarshal([]byte(`null`), &empty); err != nil {
		t.Fatalf("Unmarshal null: %v", err)
	}
	if empty != def {
		t.Errorf("null → %+v, want defaults %+v", empty, def)
	}

	// Полный документ сохраняет все значения как есть, включая явные false/0.
	full := def
	full.Crop = CropSettings{Enabled: false, Aspect: CropAspect1x1, Rule: CropRuleCenter, MaxTrim: 0}
	full.Resize = ResizeSettings{Enabled: false, MaxSide: 0}
	raw, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded Settings
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal full: %v", err)
	}
	if decoded != full {
		t.Errorf("полный документ изменился при декодировании:\n got %+v\nwant %+v", decoded, full)
	}
}

func TestJPEGOrientationParsing(t *testing.T) {
	base := encodeJPEG(t, gradientImage(20, 12), 85)

	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, orientation := range []int{1, 3, 6, 8} {
			withExif := insertEXIFOrientation(t, base, order, orientation)
			if got := jpegOrientation(withExif); got != orientation {
				t.Errorf("order=%v orientation=%d: получено %d", order, orientation, got)
			}
		}
	}
	if got := jpegOrientation(base); got != 1 {
		t.Errorf("без EXIF: orientation = %d, want 1", got)
	}
	if got := jpegOrientation([]byte("garbage")); got != 1 {
		t.Errorf("мусор: orientation = %d, want 1", got)
	}
}

func TestOrientationAppliedOnProcess(t *testing.T) {
	// 20x12 с EXIF Orientation=6 (поворот на 90° по часовой) должен стать 12x20.
	src := gradientImage(20, 12)
	// Запишем PNG-подобные данные как JPEG с EXIF-сегментом сразу после SOI.
	raw := encodeJPEG(t, src, 95)
	rotated := insertEXIFOrientation(t, raw, binary.LittleEndian, 6)

	res, err := New(0).Process(context.Background(), rotated, DefaultSettings())
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if res.Width != 12 || res.Height != 20 {
		t.Errorf("размер после ориентации = %dx%d, want 12x20", res.Width, res.Height)
	}
}

func TestApplyOrientationAllModes(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: uint8(y*3 + x + 1), A: 255})
		}
	}
	// src: 1 2 3 / 4 5 6
	want := map[int][]uint8{
		2: {3, 2, 1, 6, 5, 4},
		3: {6, 5, 4, 3, 2, 1},
		4: {4, 5, 6, 1, 2, 3},
		5: {1, 4, 2, 5, 3, 6}, // 2x3
		6: {4, 1, 5, 2, 6, 3}, // 2x3
		7: {6, 3, 5, 2, 4, 1}, // 2x3
		8: {3, 6, 2, 5, 1, 4}, // 2x3
	}
	for o, exp := range want {
		got := applyOrientation(src, o)
		w, h := 3, 2
		if o >= 5 {
			w, h = 2, 3 // повороты на 90° меняют ширину и высоту местами
		}
		if got.Rect.Dx() != w || got.Rect.Dy() != h {
			t.Fatalf("orientation %d: размер %dx%d, want %dx%d", o, got.Rect.Dx(), got.Rect.Dy(), w, h)
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				idx := y*w + x
				if got.NRGBAAt(x, y).R != exp[idx] {
					t.Errorf("orientation %d: (%d,%d) = %d, want %d", o, x, y, got.NRGBAAt(x, y).R, exp[idx])
				}
			}
		}
	}
}

func TestNoisyImageGate(t *testing.T) {
	// На зашумлённом изображении шумоподавление должно улучшать SSIM,
	// а не ухудшать его относительно исходника.
	rng := rand.New(rand.NewSource(42))
	w, h := 80, 60
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			noise := rng.Intn(41) - 20
			r := clampByteValue(120 + x + noise)
			g := clampByteValue(100 + y + noise)
			b := clampByteValue(90 + noise)
			src.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}
	s := DefaultSettings()
	s.Normalize.Enabled = false
	s.Color.Enabled = false
	s.Sharpen.Enabled = false
	s.Denoise.Strength = 1

	res, err := New(0).Process(context.Background(), encodePNG(t, src), s)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	// Сравниваем с исходником: денойз должен снижать шум.
	if res.Metrics.SSIM >= 0.999 {
		t.Errorf("SSIM = %v: шумоподавление не изменило изображение", res.Metrics.SSIM)
	}
	if res.Metrics.PSNR < 30 {
		t.Errorf("PSNR = %v: слишком сильное изменение", res.Metrics.PSNR)
	}
}

func clampByteValue(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}
