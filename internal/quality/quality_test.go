package quality

import (
	"image"
	"math"
	"math/rand"
	"testing"
)

func newTestImage(w, h int, seed int64) *image.NRGBA {
	rng := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(rng.Intn(256))
		img.Pix[i+1] = uint8(rng.Intn(256))
		img.Pix[i+2] = uint8(rng.Intn(256))
		img.Pix[i+3] = 255
	}
	return img
}

func TestCompareIdentical(t *testing.T) {
	img := newTestImage(96, 64, 1)
	m := Compare(img, img)
	if !math.IsInf(m.PSNR, 1) {
		t.Errorf("PSNR = %v, want +Inf", m.PSNR)
	}
	if math.Abs(m.SSIM-1) > 1e-6 {
		t.Errorf("SSIM = %v, want 1", m.SSIM)
	}
	if m.DeltaE != 0 {
		t.Errorf("DeltaE = %v, want 0", m.DeltaE)
	}
}

func TestCompareConstantShiftPSNR(t *testing.T) {
	a := newTestImage(40, 30, 2)
	for i := 0; i < len(a.Pix); i += 4 {
		a.Pix[i] %= 255 // чтобы сдвиг на +1 не переполнял uint8
	}
	b := image.NewNRGBA(a.Rect)
	copy(b.Pix, a.Pix)
	for i := 0; i < len(b.Pix); i += 4 {
		b.Pix[i]++ // сдвиг на 1 уровень по красному каналу
	}
	m := Compare(a, b)
	// MSE = 1/3, PSNR = 10*log10(255^2 / (1/3))
	want := 10 * math.Log10(255*255*3)
	if math.Abs(m.PSNR-want) > 1e-9 {
		t.Errorf("PSNR = %v, want %v", m.PSNR, want)
	}
	if m.SSIM <= 0 || m.SSIM > 1 {
		t.Errorf("SSIM = %v вне (0,1]", m.SSIM)
	}
}

func TestCompareSSIMDropsOnNoise(t *testing.T) {
	a := newTestImage(80, 80, 3)
	b := image.NewNRGBA(a.Rect)
	copy(b.Pix, a.Pix)
	rng := rand.New(rand.NewSource(4))
	for i := 0; i < len(b.Pix); i += 4 {
		for c := 0; c < 3; c++ {
			v := int(b.Pix[i+c]) + rng.Intn(161) - 80
			if v < 0 {
				v = 0
			}
			if v > 255 {
				v = 255
			}
			b.Pix[i+c] = uint8(v)
		}
	}
	m := Compare(a, b)
	if m.SSIM >= 0.9 {
		t.Errorf("SSIM = %v, ожидалось заметное снижение", m.SSIM)
	}
}

func TestDeltaEBlackWhite(t *testing.T) {
	black := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	white := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < len(white.Pix); i += 4 {
		white.Pix[i], white.Pix[i+1], white.Pix[i+2], white.Pix[i+3] = 255, 255, 255, 255
	}
	m := Compare(black, white)
	if math.Abs(m.DeltaE-100) > 0.05 {
		t.Errorf("DeltaE(black, white) = %v, want ~100", m.DeltaE)
	}
	// PSNR при разнице 255 по всем каналам равен 0 дБ.
	if math.Abs(m.PSNR) > 1e-9 {
		t.Errorf("PSNR = %v, want 0", m.PSNR)
	}
}

func TestCompareSubImageAndMismatch(t *testing.T) {
	img := newTestImage(32, 32, 5)
	sub := img.SubImage(image.Rect(4, 4, 24, 20)).(*image.NRGBA)
	m := Compare(sub, sub)
	if math.Abs(m.SSIM-1) > 1e-6 {
		t.Errorf("SSIM(sub) = %v, want 1", m.SSIM)
	}
	if got := Compare(img, sub); got != (Metrics{}) {
		t.Errorf("Compare с разными размерами = %+v, want zero", got)
	}
	if got := Compare(nil, img); got != (Metrics{}) {
		t.Errorf("Compare(nil) = %+v, want zero", got)
	}
}
