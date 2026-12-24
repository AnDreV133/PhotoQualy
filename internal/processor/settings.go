package processor

import "fmt"

// Settings — параметры цепочки обработки изображения. Это сериализуемая
// часть профиля пользователя: профили хранят разные наборы Settings.
type Settings struct {
	Normalize NormalizeSettings `json:"normalize"`
	Denoise   DenoiseSettings   `json:"denoise"`
	Color     ColorSettings     `json:"color"`
	Sharpen   SharpenSettings   `json:"sharpen"`
	Quality   QualitySettings   `json:"quality"`
}

// NormalizeSettings — приведение яркости и баланса белого.
type NormalizeSettings struct {
	Enabled      bool    `json:"enabled"`
	AutoLevels   bool    `json:"auto_levels"`
	WhiteBalance bool    `json:"white_balance"`
	Strength     float64 `json:"strength"` // 0..1 — насколько сильно применять шаг
}

// DenoiseSettings — лёгкое шумоподавление с сохранением краёв (билинейный фильтр).
type DenoiseSettings struct {
	Enabled  bool    `json:"enabled"`
	Strength float64 `json:"strength"` // 0..1 — доля смешивания с исходником
	Range    float64 `json:"range"`    // 0.01..0.3 — порог различия цветов
}

// ColorSettings — насыщенность и контраст.
type ColorSettings struct {
	Enabled    bool    `json:"enabled"`
	Saturation float64 `json:"saturation"` // 0..2, 1 — без изменений
	Contrast   float64 `json:"contrast"`   // 0..2, 1 — без изменений
}

// SharpenSettings — нерезкое маскирование (unsharp mask).
type SharpenSettings struct {
	Enabled   bool    `json:"enabled"`
	Amount    float64 `json:"amount"`    // 0..2 — сила резкости
	Threshold float64 `json:"threshold"` // 0..0.2 — минимальное отклонение от размытия
}

// QualitySettings — пороги quality gate.
type QualitySettings struct {
	MinPSNR float64 `json:"min_psnr"` // дБ
	MinSSIM float64 `json:"min_ssim"` // 0..1
}

// DefaultSettings — аккуратная базовая цепочка: нормализация → шумоподавление →
// цвет → резкость. Значения подобраны так, чтобы не пережигать кадр и проходить
// quality gate на типовых фотографиях.
func DefaultSettings() Settings {
	return Settings{
		Normalize: NormalizeSettings{
			Enabled:      true,
			AutoLevels:   true,
			WhiteBalance: true,
			Strength:     0.25,
		},
		Denoise: DenoiseSettings{
			Enabled:  true,
			Strength: 0.20,
			Range:    0.04,
		},
		Color: ColorSettings{
			Enabled:    true,
			Saturation: 1.03,
			Contrast:   1.01,
		},
		Sharpen: SharpenSettings{
			Enabled:   true,
			Amount:    0.25,
			Threshold: 0.008,
		},
		Quality: QualitySettings{
			MinPSNR: 30,
			MinSSIM: 0.95,
		},
	}
}

// Validate проверяет, что все параметры находятся в допустимых диапазонах.
func (s Settings) Validate() error {
	type bound struct {
		name     string
		value    float64
		min, max float64
	}
	bounds := []bound{
		{"normalize.strength", s.Normalize.Strength, 0, 1},
		{"denoise.strength", s.Denoise.Strength, 0, 1},
		{"denoise.range", s.Denoise.Range, 0.01, 0.3},
		{"color.saturation", s.Color.Saturation, 0, 2},
		{"color.contrast", s.Color.Contrast, 0, 2},
		{"sharpen.amount", s.Sharpen.Amount, 0, 2},
		{"sharpen.threshold", s.Sharpen.Threshold, 0, 0.2},
		{"quality.min_psnr", s.Quality.MinPSNR, 0, 100},
		{"quality.min_ssim", s.Quality.MinSSIM, 0, 1},
	}
	for _, b := range bounds {
		if b.value < b.min || b.value > b.max {
			return fmt.Errorf("параметр %s=%v вне диапазона [%v, %v]", b.name, b.value, b.min, b.max)
		}
	}
	return nil
}

// Clamp возвращает копию настроек с приведёнными к диапазонам значениями.
func (s Settings) Clamp() Settings {
	s.Normalize.Strength = clampF(s.Normalize.Strength, 0, 1)
	s.Denoise.Strength = clampF(s.Denoise.Strength, 0, 1)
	s.Denoise.Range = clampF(s.Denoise.Range, 0.01, 0.3)
	s.Color.Saturation = clampF(s.Color.Saturation, 0, 2)
	s.Color.Contrast = clampF(s.Color.Contrast, 0, 2)
	s.Sharpen.Amount = clampF(s.Sharpen.Amount, 0, 2)
	s.Sharpen.Threshold = clampF(s.Sharpen.Threshold, 0, 0.2)
	s.Quality.MinPSNR = clampF(s.Quality.MinPSNR, 0, 100)
	s.Quality.MinSSIM = clampF(s.Quality.MinSSIM, 0, 1)
	return s
}

func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
