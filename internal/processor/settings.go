package processor

import "fmt"

// Settings — параметры цепочки обработки изображения. Это сериализуемая
// часть профиля пользователя: профили хранят разные наборы Settings.
type Settings struct {
	Crop      CropSettings      `json:"crop"`
	Normalize NormalizeSettings `json:"normalize"`
	Denoise   DenoiseSettings   `json:"denoise"`
	Color     ColorSettings     `json:"color"`
	Sharpen   SharpenSettings   `json:"sharpen"`
	Resize    ResizeSettings    `json:"resize"`
	Quality   QualitySettings   `json:"quality"`
}

// Допустимые форматы кадра при кадрировании.
const (
	CropAspectOriginal = "original" // как у исходника
	CropAspect1x1      = "1:1"
	CropAspect4x5      = "4:5"
	CropAspect5x4      = "5:4"
	CropAspect3x2      = "3:2"
	CropAspect2x3      = "2:3"
	CropAspect16x9     = "16:9"
	CropAspect9x16     = "9:16"
)

// Допустимые правила композиции при кадрировании.
const (
	CropRuleAuto   = "auto"   // умное: трети для одиночного объекта, иначе центр
	CropRuleThirds = "thirds" // правило третей
	CropRuleGolden = "golden" // золотое сечение
	CropRuleCenter = "center" // ключевой объект по центру
)

const (
	// DefaultResizeMaxSide — лимит длинной стороны по умолчанию, px.
	DefaultResizeMaxSide = 4096
	// MinResizeSide и MaxResizeSide — допустимые границы лимита, px.
	MinResizeSide = 64
	MaxResizeSide = 100_000
	// DefaultCropMaxTrim — максимальная доля обрезки по линейному размеру.
	DefaultCropMaxTrim = 0.25
	// MaxCropTrim — предел настройки crop.max_trim.
	MaxCropTrim = 0.5
)

// CropSettings — автоматическое кадрирование по правилам композиции:
// ключевой объект (по карте значимости) ставится на пересечение линий сетки.
type CropSettings struct {
	Enabled bool    `json:"enabled"`
	Aspect  string  `json:"aspect"`   // original | 1:1 | 4:5 | 5:4 | 3:2 | 2:3 | 16:9 | 9:16
	Rule    string  `json:"rule"`     // auto | thirds | golden | center
	MaxTrim float64 `json:"max_trim"` // 0..0.5 — максимальная доля обрезки по линейному размеру
}

// ResizeSettings — уменьшение изображения до лимита длинной стороны.
// Ориентация определяется автоматически: у вертикальных фото ограничивается
// высота, у горизонтальных — ширина. Маленькие изображения не увеличиваются.
type ResizeSettings struct {
	Enabled bool `json:"enabled"`
	MaxSide int  `json:"max_side"` // максимальная длина большей стороны, px
}

// ValidCropAspect сообщает, поддерживается ли формат кадра.
func ValidCropAspect(aspect string) bool {
	switch aspect {
	case CropAspectOriginal, CropAspect1x1, CropAspect4x5, CropAspect5x4,
		CropAspect3x2, CropAspect2x3, CropAspect16x9, CropAspect9x16:
		return true
	}
	return false
}

// ValidCropRule сообщает, поддерживается ли правило композиции.
func ValidCropRule(rule string) bool {
	switch rule {
	case CropRuleAuto, CropRuleThirds, CropRuleGolden, CropRuleCenter:
		return true
	}
	return false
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

// DefaultSettings — аккуратная базовая цепочка: умное кадрирование по третям →
// уменьшение до 4096 px по длинной стороне → нормализация → шумоподавление →
// цвет → резкость. Значения подобраны так, чтобы не пережигать кадр и проходить
// quality gate на типовых фотографиях.
func DefaultSettings() Settings {
	return Settings{
		Crop: CropSettings{
			Enabled: true,
			Aspect:  CropAspectOriginal,
			Rule:    CropRuleAuto,
			MaxTrim: DefaultCropMaxTrim,
		},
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
		Resize: ResizeSettings{
			Enabled: true,
			MaxSide: DefaultResizeMaxSide,
		},
		Quality: QualitySettings{
			MinPSNR: 30,
			MinSSIM: 0.95,
		},
	}
}

// Validate проверяет, что все параметры находятся в допустимых диапазонах.
func (s Settings) Validate() error {
	if !ValidCropAspect(s.Crop.Aspect) {
		return fmt.Errorf("параметр crop.aspect=%q не поддерживается", s.Crop.Aspect)
	}
	if !ValidCropRule(s.Crop.Rule) {
		return fmt.Errorf("параметр crop.rule=%q не поддерживается", s.Crop.Rule)
	}
	if s.Resize.MaxSide != 0 && (s.Resize.MaxSide < MinResizeSide || s.Resize.MaxSide > MaxResizeSide) {
		return fmt.Errorf("параметр resize.max_side=%d вне диапазона [%d, %d]", s.Resize.MaxSide, MinResizeSide, MaxResizeSide)
	}
	if s.Resize.Enabled && s.Resize.MaxSide == 0 {
		return fmt.Errorf("параметр resize.max_side обязателен, когда resize.enabled=true")
	}
	type bound struct {
		name     string
		value    float64
		min, max float64
	}
	bounds := []bound{
		{"crop.max_trim", s.Crop.MaxTrim, 0, MaxCropTrim},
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
// Пустые значения новых полей (например, из профилей старого формата)
// заполняются значениями по умолчанию.
func (s Settings) Clamp() Settings {
	if s.Crop.Aspect == "" {
		s.Crop.Aspect = CropAspectOriginal
	}
	if s.Crop.Rule == "" {
		s.Crop.Rule = CropRuleAuto
	}
	s.Crop.MaxTrim = clampF(s.Crop.MaxTrim, 0, MaxCropTrim)
	if s.Resize.MaxSide == 0 {
		s.Resize.MaxSide = DefaultResizeMaxSide
	}
	s.Resize.MaxSide = clampInt(s.Resize.MaxSide, MinResizeSide, MaxResizeSide)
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
