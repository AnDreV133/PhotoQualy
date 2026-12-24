package processor

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"

	// Регистрация декодеров в image.Decode.
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

var (
	// ErrUnsupportedFormat — формат файла не поддерживается.
	ErrUnsupportedFormat = errors.New("формат изображения не поддерживается")
	// ErrCorruptImage — файл повреждён или не является изображением.
	ErrCorruptImage = errors.New("не удалось декодировать изображение")
	// ErrTooLarge — изображение превышает лимит по количеству пикселей.
	ErrTooLarge = errors.New("изображение слишком большое")
)

// SupportedFormats — человекочитаемый список форматов для подсказок в чате.
const SupportedFormats = "JPG, PNG, WebP, TIFF, BMP, GIF"

// decodeImage декодирует данные в NRGBA с учётом EXIF-ориентации.
// Размеры проверяются до полного декодирования, чтобы отсечь «бомбы».
func decodeImage(data []byte, maxPixels int) (*image.NRGBA, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if errors.Is(err, image.ErrFormat) || isUnsupportedHeader(data) {
			return nil, ErrUnsupportedFormat
		}
		return nil, fmt.Errorf("%w: %v", ErrCorruptImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("%w: некорректные размеры", ErrCorruptImage)
	}
	if maxPixels > 0 && int64(cfg.Width)*int64(cfg.Height) > int64(maxPixels) {
		return nil, fmt.Errorf("%w: %d×%d (лимит %d пикселей)", ErrTooLarge, cfg.Width, cfg.Height, maxPixels)
	}

	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorruptImage, err)
	}

	orientation := 1
	if format == "jpeg" {
		orientation = jpegOrientation(data)
	}

	nrgba := toNRGBA(decoded)
	if orientation != 1 {
		nrgba = applyOrientation(nrgba, orientation)
	}
	return nrgba, nil
}

// toNRGBA приводит любое изображение к *image.NRGBA без потери альфа-канала.
func toNRGBA(src image.Image) *image.NRGBA {
	if img, ok := src.(*image.NRGBA); ok && img.Rect.Min == (image.Point{}) {
		return img
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Rect, src, b.Min, draw.Src)
	return dst
}

// applyOrientation поворачивает/отражает изображение согласно EXIF Orientation.
func applyOrientation(src *image.NRGBA, orientation int) *image.NRGBA {
	if orientation < 2 || orientation > 8 {
		return src
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dw, dh := w, h
	if orientation >= 5 {
		dw, dh = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2: // отражение по горизонтали
				dx, dy = w-1-x, y
			case 3: // поворот на 180°
				dx, dy = w-1-x, h-1-y
			case 4: // отражение по вертикали
				dx, dy = x, h-1-y
			case 5: // транспонирование
				dx, dy = y, x
			case 6: // поворот на 90° по часовой
				dx, dy = h-1-y, x
			case 7: // транспонирование с отражением
				dx, dy = h-1-y, w-1-x
			case 8: // поворот на 90° против часовой
				dx, dy = y, w-1-x
			}
			si := y*src.Stride + x*4
			di := dy*dst.Stride + dx*4
			copy(dst.Pix[di:di+4], src.Pix[si:si+4])
		}
	}
	return dst
}
