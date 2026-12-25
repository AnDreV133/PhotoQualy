package processor

import (
	"context"
	"image"
	"math"
)

const (
	// saliencyMaxSide — максимальная сторона миниатюры для карты значимости.
	saliencyMaxSide = 192
	// saliencySpreadThreshold — порог компактности объекта: при большем
	// разбросе весов сцена считается распределённой и auto-кроп не режет кадр.
	saliencySpreadThreshold = 0.18
	// minCropSide — минимальная сторона результата кадрирования, px.
	minCropSide = 32
	// goldenPoint — точка золотого сечения: 1 - 1/φ ≈ 0.382.
	goldenPoint = 0.3819660112501051
)

// saliencyMap — карта значимости изображения: веса ячеек миниатюры,
// взвешенный центр объекта и его разброс (в долях кадра).
type saliencyMap struct {
	w, h    int
	weights []float64
	cx, cy  float64
	spread  float64
}

// applyGeometry применяет геометрические шаги: кадрирование, затем
// уменьшение до лимита длинной стороны. Исходник не изменяется.
func applyGeometry(ctx context.Context, src *image.NRGBA, s Settings) *image.NRGBA {
	img := src
	if ctx.Err() == nil {
		img = cropImage(img, s.Crop)
	}
	if ctx.Err() == nil {
		img = resizeToMaxSide(ctx, img, s.Resize)
	}
	return img
}

// cropImage кадрирует изображение по правилам композиции. При auto-правиле
// кадрируются только сцены с явным одиночным объектом (компактная карта
// значимости); распределённые сцены остаются без изменений.
func cropImage(src *image.NRGBA, s CropSettings) *image.NRGBA {
	if !s.Enabled {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w < minCropSide || h < minCropSide {
		return src
	}

	sal := analyzeSaliency(src)
	rule := s.Rule
	if rule == CropRuleAuto {
		if sal.spread > saliencySpreadThreshold {
			return src
		}
		rule = CropRuleThirds
	}

	rect, ok := cropRect(rule, s.Aspect, s.MaxTrim, sal, w, h)
	if !ok {
		return src
	}
	if rect.Dx() == w && rect.Dy() == h && rect.Min.X == 0 && rect.Min.Y == 0 {
		return src
	}
	return subImage(src, rect)
}

// cropRect выбирает окно кадрирования с целевыми пропорциями и правилом
// композиции. Для каждого кандидата (точки сетки) вычисляется максимальный
// масштаб z, при котором объект можно поставить на точку без выхода окна за
// кадр; z ограничивается снизу величиной 1-maxTrim. Среди кандидатов
// выбирается минимальная ошибка позиционирования, при равенстве — больший z.
func cropRect(rule, aspect string, maxTrim float64, sal saliencyMap, w, h int) (image.Rectangle, bool) {
	ar := cropAspectRatio(aspect, w, h)
	fw, fh := float64(w), float64(h)

	// Максимальное окно целевых пропорций, вписанное в исходник.
	baseW, baseH := fw, fh
	if fw/fh > ar {
		baseW = fh * ar
	} else {
		baseH = fw / ar
	}
	bx := baseW / fw // доля ширины исходника при z=1
	by := baseH / fh

	minZ := 1 - clampF(maxTrim, 0, MaxCropTrim)
	cx, cy := sal.cx, sal.cy

	bestErr := math.Inf(1)
	bestZ := 1.0
	bestPX, bestPY := 0.5, 0.5
	for _, p := range rulePoints(rule) {
		px, py := p[0], p[1]
		z := 1.0
		if px > 0 && px < 1 {
			zx := math.Min(cx/px, (1-cx)/(1-px)) / bx
			if zx < z {
				z = zx
			}
		}
		if py > 0 && py < 1 {
			zy := math.Min(cy/py, (1-cy)/(1-py)) / by
			if zy < z {
				z = zy
			}
		}
		if z < minZ {
			z = minZ
		}
		if z > 1 {
			z = 1
		}

		// Фактическое положение объекта после ограничения окна краями кадра.
		sw := z * bx
		sh := z * by
		ox := clampF(cx-px*sw, 0, 1-sw)
		oy := clampF(cy-py*sh, 0, 1-sh)
		err := sq(ox+px*sw-cx) + sq(oy+py*sh-cy)
		if err < bestErr-1e-12 || (math.Abs(err-bestErr) <= 1e-12 && z > bestZ+1e-12) {
			bestErr, bestZ, bestPX, bestPY = err, z, px, py
		}
	}

	bw, bh := baseW*bestZ, baseH*bestZ
	cw, ch := int(math.Round(bw)), int(math.Round(bh))
	if cw > w {
		cw = w
	}
	if ch > h {
		ch = h
	}
	if cw < minCropSide || ch < minCropSide {
		return image.Rectangle{}, false
	}

	x0f := clampF(cx*fw-bestPX*bw, 0, fw-float64(cw))
	y0f := clampF(cy*fh-bestPY*bh, 0, fh-float64(ch))
	x0 := clampInt(int(math.Round(x0f)), 0, w-cw)
	y0 := clampInt(int(math.Round(y0f)), 0, h-ch)
	return image.Rect(x0, y0, x0+cw, y0+ch), true
}

func sq(v float64) float64 { return v * v }

// rulePoints возвращает точки-кандидаты правила в долях кадра в порядке
// левый-верхний, правый-верхний, левый-нижний, правый-нижний (для center —
// одна центральная точка).
func rulePoints(rule string) [][2]float64 {
	switch rule {
	case CropRuleCenter:
		return [][2]float64{{0.5, 0.5}}
	case CropRuleGolden:
		g := goldenPoint
		return [][2]float64{{g, g}, {1 - g, g}, {g, 1 - g}, {1 - g, 1 - g}}
	default: // CropRuleThirds
		t := 1.0 / 3.0
		return [][2]float64{{t, t}, {1 - t, t}, {t, 1 - t}, {1 - t, 1 - t}}
	}
}

// cropAspectRatio возвращает отношение ширины к высоте для формата кадра.
func cropAspectRatio(aspect string, w, h int) float64 {
	switch aspect {
	case CropAspect1x1:
		return 1
	case CropAspect4x5:
		return 4.0 / 5.0
	case CropAspect5x4:
		return 5.0 / 4.0
	case CropAspect3x2:
		return 3.0 / 2.0
	case CropAspect2x3:
		return 2.0 / 3.0
	case CropAspect16x9:
		return 16.0 / 9.0
	case CropAspect9x16:
		return 9.0 / 16.0
	default: // CropAspectOriginal
		return float64(w) / float64(h)
	}
}

// subImage возвращает копию прямоугольной области исходника.
func subImage(src *image.NRGBA, r image.Rectangle) *image.NRGBA {
	r = r.Intersect(src.Rect)
	w, h := r.Dx(), r.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	if w <= 0 || h <= 0 {
		return dst
	}
	for y := 0; y < h; y++ {
		so := src.PixOffset(r.Min.X, r.Min.Y+y)
		do := y * dst.Stride
		copy(dst.Pix[do:do+w*4], src.Pix[so:so+w*4])
	}
	return dst
}

// analyzeSaliency строит детерминированную карту значимости без ИИ:
// миниатюра (box-усреднение), градиент яркости (центральные разности) и
// насыщенность, box-размытие и взвешенный центр тяжести. Гладкие и
// равномерные сцены дают большой spread и не считаются одиночным объектом.
func analyzeSaliency(src *image.NRGBA) saliencyMap {
	w, h := src.Rect.Dx(), src.Rect.Dy()
	tw, th := w, h
	if w >= h {
		if tw > saliencyMaxSide {
			tw = saliencyMaxSide
			th = max(1, int(math.Round(float64(h)*float64(tw)/float64(w))))
		}
	} else if th > saliencyMaxSide {
		th = saliencyMaxSide
		tw = max(1, int(math.Round(float64(w)*float64(th)/float64(h))))
	}

	n := tw * th
	tr := make([]float64, n)
	tg := make([]float64, n)
	tb := make([]float64, n)
	valid := make([]bool, n)
	for ty := 0; ty < th; ty++ {
		y0 := ty * h / th
		y1 := (ty + 1) * h / th
		for tx := 0; tx < tw; tx++ {
			x0 := tx * w / tw
			x1 := (tx + 1) * w / tw
			var sr, sg, sb float64
			var cnt int
			for y := y0; y < y1; y++ {
				po := src.PixOffset(src.Rect.Min.X+x0, src.Rect.Min.Y+y)
				for x := x0; x < x1; x++ {
					a := src.Pix[po+3]
					if a >= 16 {
						sr += float64(src.Pix[po])
						sg += float64(src.Pix[po+1])
						sb += float64(src.Pix[po+2])
						cnt++
					}
					po += 4
				}
			}
			if cnt == 0 {
				continue
			}
			i := ty*tw + tx
			tr[i] = sr / float64(cnt) / 255
			tg[i] = sg / float64(cnt) / 255
			tb[i] = sb / float64(cnt) / 255
			valid[i] = true
		}
	}

	luma := make([]float64, n)
	sat := make([]float64, n)
	for i := 0; i < n; i++ {
		if !valid[i] {
			continue
		}
		r, g, b := tr[i], tg[i], tb[i]
		luma[i] = lumaR*r + lumaG*g + lumaB*b
		mx := math.Max(r, math.Max(g, b))
		mn := math.Min(r, math.Min(g, b))
		sat[i] = mx - mn
	}

	raw := make([]float64, n)
	for y := 0; y < th; y++ {
		ym := max(0, y-1)
		yp := min(th-1, y+1)
		for x := 0; x < tw; x++ {
			i := y*tw + x
			if !valid[i] {
				continue
			}
			xm := max(0, x-1)
			xp := min(tw-1, x+1)

			// Отсутствующие (прозрачные) соседи заменяются текущим пикселем.
			lLeft, lRight := luma[i], luma[i]
			if valid[y*tw+xm] {
				lLeft = luma[y*tw+xm]
			}
			if valid[y*tw+xp] {
				lRight = luma[y*tw+xp]
			}
			lUp, lDown := luma[i], luma[i]
			if valid[ym*tw+x] {
				lUp = luma[ym*tw+x]
			}
			if valid[yp*tw+x] {
				lDown = luma[yp*tw+x]
			}
			// При ширине/высоте миниатюры в 1 ячейку соседей нет — градиент 0.
			gx := 0.0
			if xp > xm {
				gx = (lRight - lLeft) / float64(xp-xm)
			}
			gy := 0.0
			if yp > ym {
				gy = (lDown - lUp) / float64(yp-ym)
			}
			edge := math.Sqrt(gx*gx + gy*gy)
			edgeTerm := clampF(edge*8, 0, 1)
			raw[i] = 0.75*edgeTerm + 0.25*sat[i]
		}
	}

	radius := max(1, min(tw, th)/24)
	weights := boxBlur(raw, tw, th, radius)

	total := 0.0
	var mx, my float64
	for y := 0; y < th; y++ {
		ny := (float64(y) + 0.5) / float64(th)
		for x := 0; x < tw; x++ {
			wt := weights[y*tw+x]
			if wt <= 0 {
				continue
			}
			nx := (float64(x) + 0.5) / float64(tw)
			total += wt
			mx += wt * nx
			my += wt * ny
		}
	}
	sal := saliencyMap{w: tw, h: th, weights: weights, spread: 1}
	if total <= 1e-12 {
		// Нет значимых деталей (однотонная сцена) — объект не выделен.
		sal.cx, sal.cy = 0.5, 0.5
		return sal
	}
	sal.cx = mx / total
	sal.cy = my / total

	var vx, vy float64
	for y := 0; y < th; y++ {
		dy := (float64(y)+0.5)/float64(th) - sal.cy
		for x := 0; x < tw; x++ {
			wt := weights[y*tw+x]
			if wt <= 0 {
				continue
			}
			dx := (float64(x)+0.5)/float64(tw) - sal.cx
			vx += wt * dx * dx
			vy += wt * dy * dy
		}
	}
	sal.spread = math.Sqrt(vx/total + vy/total)
	return sal
}

// boxBlur — разделимое box-размытие с повтором крайних пикселей.
func boxBlur(src []float64, w, h, radius int) []float64 {
	if radius <= 0 || w <= 0 || h <= 0 {
		return append([]float64(nil), src...)
	}
	denom := float64(2*radius + 1)
	tmp := make([]float64, len(src))
	for y := 0; y < h; y++ {
		row := y * w
		sum := 0.0
		for k := -radius; k <= radius; k++ {
			sum += src[row+clampInt(k, 0, w-1)]
		}
		tmp[row] = sum / denom
		for x := 1; x < w; x++ {
			add := clampInt(x+radius, 0, w-1)
			rem := clampInt(x-radius-1, 0, w-1)
			sum += src[row+add] - src[row+rem]
			tmp[row+x] = sum / denom
		}
	}
	out := make([]float64, len(src))
	for x := 0; x < w; x++ {
		sum := 0.0
		for k := -radius; k <= radius; k++ {
			sum += tmp[clampInt(k, 0, h-1)*w+x]
		}
		out[x] = sum / denom
		for y := 1; y < h; y++ {
			add := clampInt(y+radius, 0, h-1)*w + x
			rem := clampInt(y-radius-1, 0, h-1)*w + x
			sum += tmp[add] - tmp[rem]
			out[y*w+x] = sum / denom
		}
	}
	return out
}

// resizeToMaxSide уменьшает изображение так, чтобы длинная сторона не
// превышала maxSide. Ориентация определяется автоматически по соотношению
// сторон; маленькие изображения не увеличиваются.
func resizeToMaxSide(ctx context.Context, src *image.NRGBA, s ResizeSettings) *image.NRGBA {
	if !s.Enabled || s.MaxSide <= 0 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	var dw, dh int
	if w >= h {
		if w <= s.MaxSide {
			return src
		}
		dw = s.MaxSide
		dh = max(1, int(math.Round(float64(h)*float64(s.MaxSide)/float64(w))))
	} else {
		if h <= s.MaxSide {
			return src
		}
		dh = s.MaxSide
		dw = max(1, int(math.Round(float64(w)*float64(s.MaxSide)/float64(h))))
	}
	if dw == w && dh == h {
		return src
	}
	return resizeArea(ctx, src, dw, dh)
}

// axisWeight — вклад исходных пикселей в один пиксель результата вдоль оси.
type axisWeight struct {
	start int
	w     []float64 // нормированы к сумме 1
}

// buildAxisWeights строит веса усреднения по площади: каждый пиксель
// результата — среднее покрытых им исходных пикселей.
func buildAxisWeights(srcN, dstN int) []axisWeight {
	scale := float64(srcN) / float64(dstN)
	out := make([]axisWeight, dstN)
	for j := 0; j < dstN; j++ {
		a := float64(j) * scale
		b := float64(j+1) * scale
		i0 := max(0, int(math.Floor(a)))
		i1 := min(srcN, int(math.Ceil(b)))
		ws := make([]float64, 0, max(1, i1-i0))
		sum := 0.0
		for i := i0; i < i1; i++ {
			lo := math.Max(a, float64(i))
			hi := math.Min(b, float64(i+1))
			c := hi - lo
			if c < 0 {
				c = 0
			}
			ws = append(ws, c)
			sum += c
		}
		if sum > 0 {
			for k := range ws {
				ws[k] /= sum
			}
		}
		out[j] = axisWeight{start: i0, w: ws}
	}
	return out
}

// resizeArea уменьшает изображение усреднением по площади (area average).
// Цвета предумножаются на альфу, поэтому полупрозрачные края не получают
// тёмной каймы. Горизонтальный и вертикальный проходы объединены: каждая
// строка результата собирается из нужных строк исходника.
func resizeArea(ctx context.Context, src *image.NRGBA, dw, dh int) *image.NRGBA {
	sw, sh := src.Rect.Dx(), src.Rect.Dy()
	xw := buildAxisWeights(sw, dw)
	yw := buildAxisWeights(sh, dh)
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))

	parallelBands(dh, func(y0, y1 int) {
		acc := make([]float64, dw*4)
		for y := y0; y < y1; y++ {
			if ctx.Err() != nil {
				return
			}
			for i := range acc {
				acc[i] = 0
			}
			ywk := yw[y]
			for yi, wy := range ywk.w {
				sy := ywk.start + yi
				srcOff := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y+sy)
				for x := 0; x < dw; x++ {
					xwk := xw[x]
					var r, g, b, a float64
					for xi, wx := range xwk.w {
						sx := xwk.start + xi
						p := srcOff + sx*4
						sa := float64(src.Pix[p+3]) / 255
						wa := wx * sa
						r += float64(src.Pix[p]) * wa
						g += float64(src.Pix[p+1]) * wa
						b += float64(src.Pix[p+2]) * wa
						a += wa
					}
					idx := x * 4
					acc[idx] += r * wy
					acc[idx+1] += g * wy
					acc[idx+2] += b * wy
					acc[idx+3] += a * wy
				}
			}
			do := y * dst.Stride
			for x := 0; x < dw; x++ {
				idx := x * 4
				r, g, b, a := acc[idx], acc[idx+1], acc[idx+2], acc[idx+3]
				if a > 1e-6 {
					inv := 1 / a
					dst.Pix[do+x*4] = toByte(float32(r * inv / 255))
					dst.Pix[do+x*4+1] = toByte(float32(g * inv / 255))
					dst.Pix[do+x*4+2] = toByte(float32(b * inv / 255))
					dst.Pix[do+x*4+3] = toByte(float32(a))
				}
			}
		}
	})
	return dst
}
