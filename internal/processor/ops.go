package processor

import "math"

const (
	lumaR = 0.2126
	lumaG = 0.7152
	lumaB = 0.0722
)

// normalize выполняет серый баланс белого и растяжение уровней по перцентилям.
// Все изменения смешиваются с исходником с коэффициентом strength.
func normalize(f *floatImage, s NormalizeSettings) {
	if s.Strength <= 0 {
		return
	}

	const bins = 256
	const bandCount = 64
	type stats struct {
		sumR, sumG, sumB float64
		count            float64
		hist             [bins]float64
	}
	// Фиксированное число полос и слияние в порядке индексов дают
	// детерминированный результат независимо от планировщика горутин.
	bands := make([]stats, bandCount)
	parallelBands(bandCount, func(b0, b1 int) {
		for b := b0; b < b1; b++ {
			y0 := b * f.h / bandCount
			y1 := (b + 1) * f.h / bandCount
			st := &bands[b]
			for y := y0; y < y1; y++ {
				po := y * f.w * 3
				for x := 0; x < f.w; x++ {
					if f.alpha != nil && f.alpha[y*f.w+x] < 16 {
						continue
					}
					r, g, bb := float64(f.pix[po+x*3]), float64(f.pix[po+x*3+1]), float64(f.pix[po+x*3+2])
					st.sumR += r
					st.sumG += g
					st.sumB += bb
					st.count++
					l := lumaR*r + lumaG*g + lumaB*bb
					bin := int(l*255 + 0.5)
					if bin < 0 {
						bin = 0
					}
					if bin >= bins {
						bin = bins - 1
					}
					st.hist[bin]++
				}
			}
		}
	})

	var total stats
	for i := range bands {
		st := &bands[i]
		total.sumR += st.sumR
		total.sumG += st.sumG
		total.sumB += st.sumB
		total.count += st.count
		for j := range total.hist {
			total.hist[j] += st.hist[j]
		}
	}
	if total.count == 0 {
		return
	}

	// Коэффициенты баланса белого по «серому миру».
	gainR, gainG, gainB := 1.0, 1.0, 1.0
	if s.WhiteBalance {
		meanR := total.sumR / total.count
		meanG := total.sumG / total.count
		meanB := total.sumB / total.count
		if meanR > 1e-4 && meanG > 1e-4 && meanB > 1e-4 {
			target := (meanR + meanG + meanB) / 3
			gainR = blend(1, clampF(target/meanR, 0.8, 1.25), s.Strength)
			gainG = blend(1, clampF(target/meanG, 0.8, 1.25), s.Strength)
			gainB = blend(1, clampF(target/meanB, 0.8, 1.25), s.Strength)
		}
	}

	lo, hi := 0.0, 1.0
	if s.AutoLevels {
		lo = percentile(total.hist[:], total.count, 0.005)
		hi = percentile(total.hist[:], total.count, 0.995)
		if hi-lo < 0.05 {
			lo, hi = 0, 1
		}
	}
	levelsStrength := s.Strength
	if lo == 0 && hi == 1 {
		levelsStrength = 0
	}

	parallelBands(f.h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			po := y * f.w * 3
			for x := 0; x < f.w; x++ {
				i := po + x*3
				r := clamp01(float32(float64(f.pix[i]) * gainR))
				g := clamp01(float32(float64(f.pix[i+1]) * gainG))
				b := clamp01(float32(float64(f.pix[i+2]) * gainB))
				if levelsStrength > 0 {
					r = float32(blend(float64(r), clampF((float64(r)-lo)/(hi-lo), 0, 1), levelsStrength))
					g = float32(blend(float64(g), clampF((float64(g)-lo)/(hi-lo), 0, 1), levelsStrength))
					b = float32(blend(float64(b), clampF((float64(b)-lo)/(hi-lo), 0, 1), levelsStrength))
				}
				f.pix[i], f.pix[i+1], f.pix[i+2] = r, g, b
			}
		}
	})
}

func percentile(hist []float64, total, p float64) float64 {
	target := total * p
	var cum float64
	for i, h := range hist {
		cum += h
		if cum >= target {
			return float64(i) / 255
		}
	}
	return 1
}

// denoise — билатеральный фильтр 3×3 с таблицей весов по разнице цветов.
// Пишет результат в dst (не алиасит f.pix).
func denoise(f *floatImage, s DenoiseSettings, dst []float32) {
	w, h := f.w, f.h
	sigma := s.Range
	limit := 3 * sigma // дальше гауссово окно практически нулевое
	invLimit := 1.0 / limit

	const tableSize = 1024
	var table [tableSize]float32
	for i := range table {
		d2 := float64(i) / float64(tableSize-1) * limit
		table[i] = float32(math.Exp(-d2 / (2 * sigma * sigma)))
	}

	// Пространственные веса ядра 3×3: [1 2 1] × [1 2 1]. Нормировка не нужна:
	// итоговый вес делится на сумму весов sw.
	spatial := [3][3]float32{{1, 2, 1}, {2, 4, 2}, {1, 2, 1}}
	strength := float32(s.Strength)

	parallelBands(h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			for x := 0; x < w; x++ {
				ci := (y*w + x) * 3
				cr, cg, cb := f.pix[ci], f.pix[ci+1], f.pix[ci+2]
				var sr, sg, sb, sw float32
				for ky := -1; ky <= 1; ky++ {
					yy := clampInt(y+ky, 0, h-1)
					for kx := -1; kx <= 1; kx++ {
						xx := clampInt(x+kx, 0, w-1)
						ni := (yy*w + xx) * 3
						nr, ng, nb := f.pix[ni], f.pix[ni+1], f.pix[ni+2]
						dr, dg, db := nr-cr, ng-cg, nb-cb
						d2 := float64((dr*dr + dg*dg + db*db) / 3)
						var wr float32
						if d2 < limit {
							wr = spatial[ky+1][kx+1] * table[int(d2*invLimit*(tableSize-1)+0.5)]
						}
						sr += wr * nr
						sg += wr * ng
						sb += wr * nb
						sw += wr
					}
				}
				if sw > 0 {
					inv := 1 / sw
					r := cr + (sr*inv-cr)*strength
					g := cg + (sg*inv-cg)*strength
					b := cb + (sb*inv-cb)*strength
					dst[ci], dst[ci+1], dst[ci+2] = clamp01(r), clamp01(g), clamp01(b)
				} else {
					dst[ci], dst[ci+1], dst[ci+2] = cr, cg, cb
				}
			}
		}
	})
}

// colorAdjust меняет насыщенность и контраст в пространстве sRGB.
func colorAdjust(f *floatImage, s ColorSettings) {
	sat := float32(s.Saturation)
	con := float32(s.Contrast)
	if sat == 1 && con == 1 {
		return
	}
	parallelBands(f.h, func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			po := y * f.w * 3
			for x := 0; x < f.w; x++ {
				i := po + x*3
				r, g, b := f.pix[i], f.pix[i+1], f.pix[i+2]
				l := lumaR*r + lumaG*g + lumaB*b
				r = l + (r-l)*sat
				g = l + (g-l)*sat
				b = l + (b-l)*sat
				r = (r-0.5)*con + 0.5
				g = (g-0.5)*con + 0.5
				b = (b-0.5)*con + 0.5
				f.pix[i], f.pix[i+1], f.pix[i+2] = clamp01(r), clamp01(g), clamp01(b)
			}
		}
	})
}

// sharpen — unsharp mask с гауссовым размытием (sigma = 1, радиус 2).
// Горизонтальное размытие считается потоково через кольцевой буфер из 5 строк,
// поэтому дополнительная память — только dst размером с изображение.
func sharpen(f *floatImage, s SharpenSettings, dst []float32) {
	const radius = 2
	kernel := gaussianKernel(1.0, radius)
	amount := float32(s.Amount)
	threshold := float32(s.Threshold)
	w, h := f.w, f.h

	parallelBands(h, func(y0, y1 int) {
		const ringSize = 2*radius + 1
		ring := make([]float32, ringSize*w*3)
		row := make([]float32, w*3)

		for r := y0 - radius; r <= y1-1+radius; r++ {
			rr := clampInt(r, 0, h-1)
			slot := ((r % ringSize) + ringSize) % ringSize
			horizBlurRow(f, rr, kernel, ring[slot*w*3:(slot+1)*w*3])

			y := r - radius
			if y < y0 || y >= y1 {
				continue
			}
			// Вертикальное размытие строки y из кольца.
			for x := 0; x < w; x++ {
				var sr, sg, sb float32
				for k := -radius; k <= radius; k++ {
					rs := (((y + k) % ringSize) + ringSize) % ringSize
					ki := (rs*w + x) * 3
					kw := kernel[k+radius]
					sr += kw * ring[ki]
					sg += kw * ring[ki+1]
					sb += kw * ring[ki+2]
				}
				row[x*3], row[x*3+1], row[x*3+2] = sr, sg, sb
			}

			srcOff := y * w * 3
			for x := 0; x < w*3; x++ {
				orig := f.pix[srcOff+x]
				diff := orig - row[x]
				if diff > threshold || diff < -threshold {
					dst[srcOff+x] = clamp01(orig + amount*diff)
				} else {
					dst[srcOff+x] = orig
				}
			}
		}
	})
}

// horizBlurRow размывает одну строку f по горизонтали (границы — clamp).
func horizBlurRow(f *floatImage, y int, kernel []float32, dst []float32) {
	w := f.w
	off := y * w * 3
	radius := len(kernel) / 2
	for x := 0; x < w; x++ {
		var sr, sg, sb float32
		for k := -radius; k <= radius; k++ {
			xx := clampInt(x+k, 0, w-1)
			kw := kernel[k+radius]
			si := off + xx*3
			sr += kw * f.pix[si]
			sg += kw * f.pix[si+1]
			sb += kw * f.pix[si+2]
		}
		dst[x*3], dst[x*3+1], dst[x*3+2] = sr, sg, sb
	}
}

func gaussianKernel(sigma float64, radius int) []float32 {
	k := make([]float32, 2*radius+1)
	var sum float64
	for i := -radius; i <= radius; i++ {
		v := math.Exp(-float64(i*i) / (2 * sigma * sigma))
		k[i+radius] = float32(v)
		sum += v
	}
	for i := range k {
		k[i] = float32(float64(k[i]) / sum)
	}
	return k
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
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

func blend(a, b, t float64) float64 {
	return a + (b-a)*t
}
