// Package processor реализует детерминированную цепочку обработки изображений
// без ИИ: декодирование, кадрирование по правилам композиции, уменьшение до
// лимита длинной стороны, нормализация, шумоподавление, цвет, резкость,
// расчёт метрик качества и кодирование в PNG.
package processor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"time"

	"github.com/photoqualy/photoqualy/internal/quality"
)

// Gate — результат quality gate: прошёл ли файл пороги PSNR/SSIM.
type Gate struct {
	Passed bool
	Failed []string // названия непройденных проверок: "PSNR", "SSIM"
}

// Result — результат обработки одного изображения.
type Result struct {
	Image    *image.NRGBA
	Width    int
	Height   int
	Metrics  quality.Metrics
	Gate     Gate
	Duration time.Duration
}

// Processor — потокобезопасный обработчик изображений. Не хранит состояния
// между вызовами, все параметры приходят вместе с запросом.
type Processor struct {
	maxPixels int
}

// New создаёт обработчик. maxPixels ограничивает число пикселей входного
// изображения (<= 0 — без ограничения).
func New(maxPixels int) *Processor {
	return &Processor{maxPixels: maxPixels}
}

// Process декодирует изображение, применяет геометрию (кадрирование и ресайз)
// и цепочку обработки из settings, после чего считает метрики результата
// относительно геометрического референса — исходника после EXIF-ориентации,
// кадрирования и уменьшения.
func (p *Processor) Process(ctx context.Context, data []byte, settings Settings) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	start := time.Now()
	settings = settings.Clamp()

	src, err := decodeImage(data, p.maxPixels)
	if err != nil {
		return Result{}, err
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	geom := applyGeometry(ctx, src, settings)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	dst := applyPipeline(ctx, geom, settings)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	metrics := quality.Compare(geom, dst)
	return Result{
		Image:    dst,
		Width:    dst.Rect.Dx(),
		Height:   dst.Rect.Dy(),
		Metrics:  metrics,
		Gate:     evaluateGate(metrics, settings.Quality),
		Duration: time.Since(start),
	}, nil
}

func evaluateGate(m quality.Metrics, q QualitySettings) Gate {
	gate := Gate{Passed: true}
	if m.PSNR < q.MinPSNR {
		gate.Passed = false
		gate.Failed = append(gate.Failed, "PSNR")
	}
	if m.SSIM < q.MinSSIM {
		gate.Passed = false
		gate.Failed = append(gate.Failed, "SSIM")
	}
	return gate
}

// EncodePNG кодирует изображение в PNG без потерь.
func EncodePNG(img *image.NRGBA) ([]byte, error) {
	if img == nil {
		return nil, errors.New("processor: nil image")
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("encode png: %w", err)
	}
	return buf.Bytes(), nil
}

// isUnsupportedHeader распознаёт популярные форматы, которые не декодируются
// стандартной библиотекой и x/image, чтобы вернуть понятную ошибку формата.
func isUnsupportedHeader(data []byte) bool {
	// HEIC/HEIF/AVIF (ISO Base Media): сигнатура "ftyp" со смещения 4.
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		return true
	}
	return false
}
