// Package quality вычисляет объективные метрики качества изображения:
// PSNR, SSIM и среднее цветовое отклонение ΔE (CIE76).
package quality

import (
	"image"
	"math"
	"runtime"
	"sync"
)

// Metrics — метрики результата относительно исходного изображения.
type Metrics struct {
	PSNR   float64 // пиковое отношение сигнал/шум, дБ (+Inf для идентичных изображений)
	SSIM   float64 // индекс структурного сходства, 0..1
	DeltaE float64 // среднее цветовое отклонение CIE76
}

const (
	// Параметры стандартного SSIM: гауссово окно 11x11, sigma = 1.5.
	ssimK1      = 0.01
	ssimK2      = 0.03
	ssimMax     = 255.0
	gaussRadius = 5
	gaussSigma  = 1.5

	stripeRows = 32
)

var (
	ssimC1 = math.Pow(ssimK1*ssimMax, 2)
	ssimC2 = math.Pow(ssimK2*ssimMax, 2)

	gauss1D = buildGaussWeights()
	linLUT  = buildLinearLUT()
)

// Compare считает PSNR, SSIM и ΔE между исходным (a) и обработанным (b)
// изображениями. Изображения должны иметь одинаковый размер; иначе
// возвращаются нулевые значения.
func Compare(a, b *image.NRGBA) Metrics {
	if a == nil || b == nil {
		return Metrics{}
	}
	w, h := a.Rect.Dx(), a.Rect.Dy()
	if w <= 0 || h <= 0 || w != b.Rect.Dx() || h != b.Rect.Dy() {
		return Metrics{}
	}

	stripes := (h + stripeRows - 1) / stripeRows
	partials := make([]stripeStats, stripes)

	workers := runtime.GOMAXPROCS(0)
	if workers > stripes {
		workers = stripes
	}
	if workers < 1 {
		workers = 1
	}

	jobs := make(chan int)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := newStripeBuffers(w, stripeRows)
			for idx := range jobs {
				y0 := idx * stripeRows
				y1 := min(y0+stripeRows, h)
				partials[idx] = computeStripe(a, b, w, h, y0, y1, buf)
			}
		}()
	}
	for idx := 0; idx < stripes; idx++ {
		jobs <- idx
	}
	close(jobs)
	wg.Wait()

	var sse, deSum, ssimSum float64
	for _, p := range partials {
		sse += p.sse
		deSum += p.deSum
		ssimSum += p.ssimSum
	}

	pixels := float64(w) * float64(h)
	m := Metrics{
		SSIM:   ssimSum / pixels,
		DeltaE: deSum / pixels,
	}
	mse := sse / (3 * pixels)
	if mse == 0 {
		m.PSNR = math.Inf(1)
	} else {
		m.PSNR = 10 * math.Log10(ssimMax*ssimMax/mse)
	}
	return m
}

type stripeStats struct {
	sse     float64
	deSum   float64
	ssimSum float64
}

type stripeBuffers struct {
	extRows int

	// grayscale-строки исходного и обработанного изображений (с запасом сверху и снизу)
	gA, gB []float32

	// горизонтально размытые map-ы для SSIM
	hA, hB, hAA, hBB, hAB []float32
}

func newStripeBuffers(w, rows int) *stripeBuffers {
	ext := rows + 2*gaussRadius
	size := ext * w
	return &stripeBuffers{
		extRows: ext,
		gA:      make([]float32, size),
		gB:      make([]float32, size),
		hA:      make([]float32, size),
		hB:      make([]float32, size),
		hAA:     make([]float32, size),
		hBB:     make([]float32, size),
		hAB:     make([]float32, size),
	}
}

func computeStripe(a, b *image.NRGBA, w, h, y0, y1 int, buf *stripeBuffers) stripeStats {
	// Шаг 1. Строки яркости с вертикальным запасом радиуса окна SSIM
	// и их горизонтальное размытие (включая квадраты и произведение).
	for idx := 0; idx < buf.extRows; idx++ {
		gy := clampInt(y0-gaussRadius+idx, 0, h-1)
		rowOff := idx * w

		offA := a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+gy)
		offB := b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+gy)
		for x := 0; x < w; x++ {
			pa := a.Pix[offA+x*4 : offA+x*4+3]
			pb := b.Pix[offB+x*4 : offB+x*4+3]
			buf.gA[rowOff+x] = luma(pa[0], pa[1], pa[2])
			buf.gB[rowOff+x] = luma(pb[0], pb[1], pb[2])
		}

		for x := 0; x < w; x++ {
			var sa, sb, saa, sbb, sab float32
			for k := -gaussRadius; k <= gaussRadius; k++ {
				weight := float32(gauss1D[absInt(k)])
				xx := clampInt(x+k, 0, w-1)
				va := buf.gA[rowOff+xx]
				vb := buf.gB[rowOff+xx]
				sa += weight * va
				sb += weight * vb
				saa += weight * va * va
				sbb += weight * vb * vb
				sab += weight * va * vb
			}
			buf.hA[rowOff+x] = sa
			buf.hB[rowOff+x] = sb
			buf.hAA[rowOff+x] = saa
			buf.hBB[rowOff+x] = sbb
			buf.hAB[rowOff+x] = sab
		}
	}

	// Шаг 2. Вертикальное размытие, SSIM-карта, PSNR и ΔE по строкам полосы.
	var st stripeStats
	for y := y0; y < y1; y++ {
		center := (y-y0)*w + gaussRadius*w
		offA := a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y+y)
		offB := b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y+y)

		for x := 0; x < w; x++ {
			var mu1, mu2, m1sq, m2sq, m12 float32
			for k := -gaussRadius; k <= gaussRadius; k++ {
				weight := float32(gauss1D[absInt(k)])
				idx := center + k*w + x
				mu1 += weight * buf.hA[idx]
				mu2 += weight * buf.hB[idx]
				m1sq += weight * buf.hAA[idx]
				m2sq += weight * buf.hBB[idx]
				m12 += weight * buf.hAB[idx]
			}
			var1 := float64(m1sq - mu1*mu1)
			var2 := float64(m2sq - mu2*mu2)
			cov := float64(m12 - mu1*mu2)
			if var1 < 0 {
				var1 = 0
			}
			if var2 < 0 {
				var2 = 0
			}
			mu1f, mu2f := float64(mu1), float64(mu2)
			num := (2*mu1f*mu2f + ssimC1) * (2*cov + ssimC2)
			den := (mu1f*mu1f + mu2f*mu2f + ssimC1) * (var1 + var2 + ssimC2)
			st.ssimSum += num / den

			pa := a.Pix[offA+x*4 : offA+x*4+3]
			pb := b.Pix[offB+x*4 : offB+x*4+3]
			for c := 0; c < 3; c++ {
				d := float64(pa[c]) - float64(pb[c])
				st.sse += d * d
			}
			st.deSum += deltaE76(pa, pb)
		}
	}
	return st
}

func luma(r, g, b uint8) float32 {
	return 0.2126*float32(r) + 0.7152*float32(g) + 0.0722*float32(b)
}

func buildGaussWeights() []float64 {
	w := make([]float64, gaussRadius+1)
	var sum float64
	for i := 0; i <= gaussRadius; i++ {
		v := math.Exp(-0.5 * float64(i*i) / (gaussSigma * gaussSigma))
		w[i] = v
		if i == 0 {
			sum += v
		} else {
			sum += 2 * v
		}
	}
	for i := range w {
		w[i] /= sum
	}
	return w
}

func buildLinearLUT() [256]float64 {
	var lut [256]float64
	for i := range lut {
		c := float64(i) / 255
		if c <= 0.04045 {
			lut[i] = c / 12.92
		} else {
			lut[i] = math.Pow((c+0.055)/1.055, 2.4)
		}
	}
	return lut
}

// deltaE76 считает расстояние CIE76 между двумя цветами sRGB (D65).
func deltaE76(a, b []uint8) float64 {
	l1, a1, b1 := rgbToLab(a[0], a[1], a[2])
	l2, a2, b2 := rgbToLab(b[0], b[1], b[2])
	dl, da, db := l1-l2, a1-a2, b1-b2
	return math.Sqrt(dl*dl + da*da + db*db)
}

func rgbToLab(r, g, b uint8) (float64, float64, float64) {
	rl, gl, bl := linLUT[r], linLUT[g], linLUT[b]

	// sRGB → XYZ (D65)
	x := (0.4124564*rl + 0.3575761*gl + 0.1804375*bl) / 0.95047
	y := 0.2126729*rl + 0.7151522*gl + 0.0721750*bl
	z := (0.0193339*rl + 0.1191920*gl + 0.9503041*bl) / 1.08883

	fx, fy, fz := labF(x), labF(y), labF(z)
	return 116*fy - 16, 500 * (fx - fy), 200 * (fy - fz)
}

func labF(t float64) float64 {
	const delta = 6.0 / 29.0
	if t > delta*delta*delta {
		return math.Cbrt(t)
	}
	return t/(3*delta*delta) + 4.0/29.0
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
