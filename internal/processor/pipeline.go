package processor

import (
	"context"
	"image"
	"runtime"
	"sync"
)

// floatImage — рабочее представление изображения в pipeline: три цветовых
// канала в float32 (0..1) и отдельный альфа-канал без изменений.
type floatImage struct {
	w, h  int
	pix   []float32 // R,G,B,R,G,B,... длиной w*h*3
	alpha []uint8   // nil, если все пиксели непрозрачны
}

// applyPipeline выполняет цветовые шаги цепочки над копией изображения.
// Геометрия (кадрирование и ресайз) применяется раньше, в applyGeometry.
// Вход не изменяется: он нужен как референс для расчёта метрик качества.
func applyPipeline(ctx context.Context, src *image.NRGBA, s Settings) *image.NRGBA {
	f := toFloat(src)

	needScratch := (s.Denoise.Enabled && s.Denoise.Strength > 0) ||
		(s.Sharpen.Enabled && s.Sharpen.Amount > 0)
	var scratch []float32
	if needScratch {
		scratch = make([]float32, len(f.pix))
	}

	if s.Normalize.Enabled && ctx.Err() == nil {
		normalize(f, s.Normalize)
	}
	if s.Denoise.Enabled && s.Denoise.Strength > 0 && ctx.Err() == nil {
		denoise(f, s.Denoise, scratch)
		f.pix, scratch = scratch, f.pix
	}
	if s.Color.Enabled && ctx.Err() == nil {
		colorAdjust(f, s.Color)
	}
	if s.Sharpen.Enabled && s.Sharpen.Amount > 0 && ctx.Err() == nil {
		sharpen(f, s.Sharpen, scratch)
		f.pix, scratch = scratch, f.pix
	}

	return fromFloat(f)
}

// parallelBands делит диапазон [0, n) на непрерывные полосы и выполняет fn
// параллельно. Каждая полоса обрабатывается одним вызовом fn(begin, end).
// Результат детерминирован: разбиение зависит только от n и GOMAXPROCS.
func parallelBands(n int, fn func(begin, end int)) {
	if n <= 0 {
		return
	}
	bands := runtime.GOMAXPROCS(0)
	if bands > n {
		bands = n
	}
	if bands <= 1 {
		fn(0, n)
		return
	}
	var wg sync.WaitGroup
	wg.Add(bands)
	for b := 0; b < bands; b++ {
		begin := b * n / bands
		end := (b + 1) * n / bands
		go func() {
			defer wg.Done()
			fn(begin, end)
		}()
	}
	wg.Wait()
}

func toFloat(src *image.NRGBA) *floatImage {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	f := &floatImage{w: w, h: h, pix: make([]float32, w*h*3)}

	hasAlpha := false
	for i := 3; i < len(src.Pix); i += 4 {
		if src.Pix[i] != 255 {
			hasAlpha = true
			break
		}
	}
	if hasAlpha {
		f.alpha = make([]uint8, w*h)
	}

	parallelBands(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			so := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y+y)
			po := y * w * 3
			for x := 0; x < w; x++ {
				f.pix[po+x*3] = float32(src.Pix[so+x*4]) / 255
				f.pix[po+x*3+1] = float32(src.Pix[so+x*4+1]) / 255
				f.pix[po+x*3+2] = float32(src.Pix[so+x*4+2]) / 255
				if hasAlpha {
					f.alpha[y*w+x] = src.Pix[so+x*4+3]
				}
			}
		}
	})
	return f
}

func fromFloat(f *floatImage) *image.NRGBA {
	w, h := f.w, f.h
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	parallelBands(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			do := y * dst.Stride
			po := y * w * 3
			for x := 0; x < w; x++ {
				dst.Pix[do+x*4] = toByte(f.pix[po+x*3])
				dst.Pix[do+x*4+1] = toByte(f.pix[po+x*3+1])
				dst.Pix[do+x*4+2] = toByte(f.pix[po+x*3+2])
				if f.alpha != nil {
					dst.Pix[do+x*4+3] = f.alpha[y*w+x]
				} else {
					dst.Pix[do+x*4+3] = 255
				}
			}
		}
	})
	return dst
}

// toByte переводит значение 0..1 в 0..255 с округлением и насыщением.
func toByte(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(v*255 + 0.5)
}
