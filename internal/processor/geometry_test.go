package processor

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"math"
	"testing"
)

// objectImage рисует однотонный фон и контрастный прямоугольный «объект».
func objectImage(w, h int, rect image.Rectangle, bg, fg color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := bg
			if image.Pt(x, y).In(rect) {
				c = fg
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func centerObjectImage(w, h int, cx, cy, rw, rh int) *image.NRGBA {
	rect := image.Rect(cx-rw/2, cy-rh/2, cx-rw/2+rw, cy-rh/2+rh)
	return objectImage(w, h, rect,
		color.NRGBA{R: 12, G: 12, B: 12, A: 255},
		color.NRGBA{R: 245, G: 240, B: 235, A: 255})
}

func checkerboardImage(w, h, cell int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(20)
			if ((x/cell)+(y/cell))%2 == 0 {
				v = 235
			}
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

// brightCentroid возвращает центр тяжести ярких пикселей (luma > 128).
func brightCentroid(img *image.NRGBA) (cx, cy float64, ok bool) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	var total, sx, sy float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			l := lumaR*float64(c.R) + lumaG*float64(c.G) + lumaB*float64(c.B)
			if l <= 128 {
				continue
			}
			total++
			sx += (float64(x) + 0.5) / float64(w)
			sy += (float64(y) + 0.5) / float64(h)
		}
	}
	if total == 0 {
		return 0, 0, false
	}
	return sx / total, sy / total, true
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestAnalyzeSaliencyCompactVsDiffuse(t *testing.T) {
	compact := centerObjectImage(240, 160, 180, 40, 24, 24)
	sal := analyzeSaliency(compact)
	if sal.spread > saliencySpreadThreshold {
		t.Errorf("компактный объект: spread = %.3f, want <= %.2f", sal.spread, saliencySpreadThreshold)
	}
	if absF(sal.cx-0.75) > 0.02 || absF(sal.cy-0.25) > 0.02 {
		t.Errorf("центр объекта = (%.3f, %.3f), want ~(0.75, 0.25)", sal.cx, sal.cy)
	}

	diffuse := gradientImage(192, 144)
	sal = analyzeSaliency(diffuse)
	if sal.spread <= saliencySpreadThreshold {
		t.Errorf("градиент: spread = %.3f, want > %.2f", sal.spread, saliencySpreadThreshold)
	}

	checker := checkerboardImage(192, 144, 8)
	sal = analyzeSaliency(checker)
	if sal.spread <= saliencySpreadThreshold {
		t.Errorf("шахматка: spread = %.3f, want > %.2f", sal.spread, saliencySpreadThreshold)
	}

	uniform := objectImage(80, 60, image.Rectangle{}, color.NRGBA{R: 77, G: 88, B: 99, A: 255}, color.NRGBA{})
	sal = analyzeSaliency(uniform)
	if sal.spread <= saliencySpreadThreshold {
		t.Errorf("однотонное изображение: spread = %.3f, want > %.2f", sal.spread, saliencySpreadThreshold)
	}

	// Тонкие изображения (миниатюра 1 пиксель по одной стороне): без NaN.
	for _, thin := range []*image.NRGBA{gradientImage(1, 200), gradientImage(200, 1)} {
		sal = analyzeSaliency(thin)
		if math.IsNaN(sal.cx) || math.IsNaN(sal.cy) || math.IsNaN(sal.spread) || sal.spread < 0 {
			t.Errorf("тонкое изображение %dx%d: некорректная карта %+v", thin.Rect.Dx(), thin.Rect.Dy(), sal)
		}
	}
}

func TestCropSmartThirdsPlacesObjectOnGrid(t *testing.T) {
	src := centerObjectImage(240, 160, 180, 40, 24, 24)
	cs := CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleAuto, MaxTrim: DefaultCropMaxTrim}
	out := cropImage(src, cs)

	w, h := out.Rect.Dx(), out.Rect.Dy()
	zoom := float64(w) / 240
	if zoom < 0.73 || zoom > 0.76 {
		t.Errorf("линейный масштаб кропа = %.3f, want около 0.75", zoom)
	}
	if absF(float64(w)/float64(h)-240.0/160.0) > 0.02 {
		t.Errorf("пропорции после кропа = %dx%d, want как у исходника", w, h)
	}

	cx, cy, ok := brightCentroid(out)
	if !ok {
		t.Fatal("объект пропал после кропа")
	}
	// Объект должен оказаться на одном из пересечений третей.
	near := func(v, target float64) bool { return absF(v-target) < 0.03 }
	if !((near(cx, 1.0/3) || near(cx, 2.0/3)) && (near(cy, 1.0/3) || near(cy, 2.0/3))) {
		t.Errorf("центр объекта после кропа = (%.3f, %.3f), want пересечение третей", cx, cy)
	}
}

func TestCropCenterRuleSquareAspect(t *testing.T) {
	src := centerObjectImage(240, 160, 150, 80, 24, 24)
	cs := CropSettings{Enabled: true, Aspect: CropAspect1x1, Rule: CropRuleCenter, MaxTrim: DefaultCropMaxTrim}
	out := cropImage(src, cs)

	w, h := out.Rect.Dx(), out.Rect.Dy()
	if w != h || w < 158 || w > 160 {
		t.Fatalf("размер = %dx%d, want квадрат около 160x160", w, h)
	}
	cx, cy, ok := brightCentroid(out)
	if !ok {
		t.Fatal("объект пропал после кропа")
	}
	if absF(cx-0.5) > 0.02 || absF(cy-0.5) > 0.02 {
		t.Errorf("центр объекта = (%.3f, %.3f), want (0.5, 0.5)", cx, cy)
	}
}

func TestCropAspect4x5(t *testing.T) {
	src := centerObjectImage(300, 200, 150, 100, 24, 24)
	cs := CropSettings{Enabled: true, Aspect: CropAspect4x5, Rule: CropRuleCenter, MaxTrim: DefaultCropMaxTrim}
	out := cropImage(src, cs)
	w, h := out.Rect.Dx(), out.Rect.Dy()
	if h < 198 || h > 200 || math.Abs(float64(w)/float64(h)-4.0/5.0) > 0.01 {
		t.Errorf("размер = %dx%d, want около 160x200 (4:5)", w, h)
	}
}

func TestCropHonorsMaxTrim(t *testing.T) {
	// Объект в углу: чтобы поставить его на треть, потребовалась бы
	// обрезка сильнее лимита, поэтому срабатывает ограничение max_trim.
	src := centerObjectImage(240, 160, 12, 12, 12, 12)

	out := cropImage(src, CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleThirds, MaxTrim: 0.25})
	if out.Rect.Dx() != 180 || out.Rect.Dy() != 120 {
		t.Errorf("max_trim=0.25: размер = %dx%d, want 180x120", out.Rect.Dx(), out.Rect.Dy())
	}

	out = cropImage(src, CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleThirds, MaxTrim: 0})
	if out.Rect.Dx() != 240 || out.Rect.Dy() != 160 {
		t.Errorf("max_trim=0: размер = %dx%d, want 240x160 (без обрезки)", out.Rect.Dx(), out.Rect.Dy())
	}

	out = cropImage(src, CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleThirds, MaxTrim: 0.5})
	if out.Rect.Dx() != 120 || out.Rect.Dy() != 80 {
		t.Errorf("max_trim=0.5: размер = %dx%d, want 120x80", out.Rect.Dx(), out.Rect.Dy())
	}
}

func TestCropAutoSkipsDiffuseScene(t *testing.T) {
	cases := map[string]*image.NRGBA{
		"градиент": gradientImage(192, 144),
		"шахматка": checkerboardImage(192, 144, 8),
	}
	for name, src := range cases {
		cs := CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleAuto, MaxTrim: DefaultCropMaxTrim}
		out := cropImage(src, cs)
		if out.Rect.Dx() != src.Rect.Dx() || out.Rect.Dy() != src.Rect.Dy() {
			t.Errorf("%s: размер = %dx%d, want без кропа %dx%d", name, out.Rect.Dx(), out.Rect.Dy(), src.Rect.Dx(), src.Rect.Dy())
		}
	}
}

func TestCropDisabledAndShortSideGuard(t *testing.T) {
	src := centerObjectImage(240, 160, 180, 40, 24, 24)
	cs := CropSettings{Enabled: false, Aspect: CropAspectOriginal, Rule: CropRuleThirds, MaxTrim: 0.25}
	if out := cropImage(src, cs); out != src {
		t.Error("выключенный кроп не должен менять изображение")
	}

	small := centerObjectImage(40, 20, 30, 10, 10, 10)
	cs.Enabled = true
	if out := cropImage(small, cs); out != small {
		t.Errorf("изображение 40x20 не должно кадрироваться: %dx%d", out.Rect.Dx(), out.Rect.Dy())
	}
	small2 := centerObjectImage(30, 60, 15, 12, 10, 10)
	if out := cropImage(small2, cs); out != small2 {
		t.Errorf("изображение 30x60 не должно кадрироваться: %dx%d", out.Rect.Dx(), out.Rect.Dy())
	}
}

func TestResizeToMaxSideOrientation(t *testing.T) {
	cases := []struct {
		name     string
		w, h     int
		maxSide  int
		wantW    int
		wantH    int
		disabled bool
	}{
		{"горизонтальное уменьшается", 300, 200, 100, 100, 67, false},
		{"вертикальное уменьшается", 200, 300, 100, 67, 100, false},
		{"квадратное уменьшается", 300, 300, 100, 100, 100, false},
		{"маленькое не увеличивается", 80, 60, 100, 80, 60, false},
		{"равное лимиту не меняется", 100, 80, 100, 100, 80, false},
		{"вертикальное равно лимиту", 60, 100, 100, 60, 100, false},
		{"тонкая полоса", 1000, 1, 100, 100, 1, false},
		{"выключено", 300, 200, 100, 300, 200, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := gradientImage(tc.w, tc.h)
			s := ResizeSettings{Enabled: !tc.disabled, MaxSide: tc.maxSide}
			out := resizeToMaxSide(context.Background(), src, s)
			if out.Rect.Dx() != tc.wantW || out.Rect.Dy() != tc.wantH {
				t.Errorf("размер = %dx%d, want %dx%d", out.Rect.Dx(), out.Rect.Dy(), tc.wantW, tc.wantH)
			}
		})
	}
}

func TestResizeAreaAverageAndAlpha(t *testing.T) {
	// 4 пикселя по X: 0, 0, 255, 255 → 3 пикселя: 0, 127.5, 255.
	src := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			v := uint8(0)
			if x >= 2 {
				v = 255
			}
			src.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
		}
	}
	out := resizeArea(context.Background(), src, 3, 3)
	if out.Rect.Dx() != 3 || out.Rect.Dy() != 3 {
		t.Fatalf("размер = %dx%d, want 3x3", out.Rect.Dx(), out.Rect.Dy())
	}
	for y := 0; y < 3; y++ {
		for x, want := range []uint8{0, 128, 255} {
			c := out.NRGBAAt(x, y)
			if c.R != want || c.G != want || c.B != want || c.A != 255 {
				t.Errorf("(%d,%d) = %+v, want оттенок %d", x, y, c, want)
				break
			}
		}
	}

	// Полупрозрачность: прозрачный красный + непрозрачный синий → синий
	// с альфой 128, без тёмной каймы от прозрачного красного.
	alphaSrc := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	alphaSrc.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 0})
	alphaSrc.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
	alphaOut := resizeArea(context.Background(), alphaSrc, 1, 1)
	if got := alphaOut.NRGBAAt(0, 0); got != (color.NRGBA{R: 0, G: 0, B: 255, A: 128}) {
		t.Errorf("пиксель после ресайза с альфой = %+v, want {0 0 255 128}", got)
	}
}

func TestGeometryDeterministic(t *testing.T) {
	src := centerObjectImage(240, 160, 180, 40, 24, 24)
	cs := CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleAuto, MaxTrim: DefaultCropMaxTrim}
	c1 := cropImage(src, cs)
	c2 := cropImage(src, cs)
	if !bytes.Equal(c1.Pix, c2.Pix) {
		t.Fatal("кадрирование не детерминировано")
	}
	r1 := resizeToMaxSide(context.Background(), c1, ResizeSettings{Enabled: true, MaxSide: 100})
	r2 := resizeToMaxSide(context.Background(), c2, ResizeSettings{Enabled: true, MaxSide: 100})
	if !bytes.Equal(r1.Pix, r2.Pix) {
		t.Fatal("ресайз не детерминирован")
	}
}

func TestProcessMetricsRelativeToGeometryReference(t *testing.T) {
	// Цветовые шаги выключены: результат совпадает с геометрическим
	// референсом (кроп + ресайз), поэтому PSNR = +Inf, SSIM = 1, ΔE = 0.
	// Если бы метрики считались против исходника, размеры не совпали бы.
	src := centerObjectImage(240, 160, 180, 40, 24, 24)
	s := Settings{
		Crop:   CropSettings{Enabled: true, Aspect: CropAspectOriginal, Rule: CropRuleAuto, MaxTrim: DefaultCropMaxTrim},
		Resize: ResizeSettings{Enabled: true, MaxSide: 120},
		Color:  ColorSettings{Saturation: 1, Contrast: 1},
		Quality: QualitySettings{
			MinPSNR: DefaultSettings().Quality.MinPSNR,
			MinSSIM: DefaultSettings().Quality.MinSSIM,
		},
	}
	res, err := New(0).Process(context.Background(), encodePNG(t, src), s)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if res.Width != 120 || res.Height == 0 || res.Height >= 120 {
		t.Fatalf("размер результата = %dx%d, want длинная сторона 120", res.Width, res.Height)
	}
	if !math.IsInf(res.Metrics.PSNR, 1) {
		t.Errorf("PSNR = %v, want +Inf", res.Metrics.PSNR)
	}
	if res.Metrics.SSIM < 0.9999 {
		t.Errorf("SSIM = %v, want ~1", res.Metrics.SSIM)
	}
	if res.Metrics.DeltaE != 0 {
		t.Errorf("ΔE = %v, want 0", res.Metrics.DeltaE)
	}
	if !res.Gate.Passed {
		t.Errorf("gate = %+v, want passed", res.Gate)
	}
}
