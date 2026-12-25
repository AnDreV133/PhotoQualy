package bot

import (
	"fmt"
	"strings"

	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
)

func progressText(files int) string {
	return fmt.Sprintf("⏳ Принял: %d %s. Обрабатываю…", files, pluralFiles(files))
}

func startText(maxFiles int, maxFileSize int64) string {
	return fmt.Sprintf(
		"Привет! Я PhotoQualy — обрабатываю фото без ИИ: только алгоритмы, цвет, свет, шум и резкость.\n\n"+
			"Пришли одно изображение или альбом (до %d %s за раз) — верну готовые PNG с метриками PSNR, SSIM и ΔE. "+
			"Имена файлов сохраняются.\n\n"+
			"Форматы: %s\nРазмер файла: до %s\n\n"+
			"/help — как это работает\n"+
			"/profile — текущий профиль обработки",
		maxFiles, pluralFilesGenitive(maxFiles), processor.SupportedFormats, formatLimit(maxFileSize))
}

func helpText(maxFiles int, maxFileSize int64) string {
	def := processor.DefaultSettings()
	geometry := "без изменения геометрии"
	if def.Resize.Enabled && def.Crop.Enabled {
		geometry = fmt.Sprintf(
			"умное кадрирование по третям (обрезка до %s по длинной стороне) и уменьшение до %d px по длинной стороне; маленькие фото не увеличиваются",
			formatPercent(def.Crop.MaxTrim), def.Resize.MaxSide)
	} else if def.Resize.Enabled {
		geometry = fmt.Sprintf("уменьшение до %d px по длинной стороне; маленькие фото не увеличиваются", def.Resize.MaxSide)
	} else if def.Crop.Enabled {
		geometry = fmt.Sprintf("кадрирование по правилам композиции (обрезка до %s по длинной стороне)", formatPercent(def.Crop.MaxTrim))
	}
	return fmt.Sprintf(
		"Как это работает\n\n"+
			"1. Пришли фото или альбом — файлы одного альбома обрабатываются вместе, одиночные файлы сразу.\n"+
			"2. Геометрия: %s.\n"+
			"3. Цепочка без ИИ: нормализация → шумоподавление → цвет → резкость. Один и тот же вход всегда даёт один и тот же результат.\n"+
			"4. Результат приходит PNG-документом: в подписи — размер, PSNR, SSIM, ΔE и время обработки.\n"+
			"5. В итоговом сообщении — средние метрики и проверка quality gate (PSNR ≥ %s dB, SSIM ≥ %s).\n\n"+
			"Форматы: %s\n"+
			"Ограничения: до %d %s в пакете, до %s каждый.\n\n"+
			"Команды:\n"+
			"/start — начать\n"+
			"/help — эта справка\n"+
			"/profile — активный профиль обработки",
		geometry,
		formatPSNR(def.Quality.MinPSNR),
		formatSSIM(def.Quality.MinSSIM),
		processor.SupportedFormats, maxFiles, pluralFilesGenitive(maxFiles), formatLimit(maxFileSize))
}

func unsupportedMediaText(maxFiles int, maxFileSize int64) string {
	return fmt.Sprintf(
		"Этот файл не похож на изображение. Пришли JPG, PNG, WebP, TIFF, BMP или GIF (до %s, до %d %s за раз).",
		formatLimit(maxFileSize), maxFiles, pluralFilesGenitive(maxFiles))
}

func privateHintText() string {
	return "Пришли изображение или альбом с изображениями — верну обработанные PNG с метриками.\n/help — подробнее."
}

func unknownCommandText() string {
	return "Неизвестная команда. Доступны: /start, /help, /profile."
}

// profileText описывает активный профиль пользователя. Пока это только
// просмотр: редактирование и переключение профилей появятся позже.
func profileText(p profile.Profile, totalProfiles int) string {
	s := p.Settings
	steps := 0
	if s.Normalize.Enabled {
		steps++
	}
	if s.Denoise.Enabled {
		steps++
	}
	if s.Color.Enabled {
		steps++
	}
	if s.Sharpen.Enabled {
		steps++
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Профиль: «%s» (активный)\n", p.Name)
	fmt.Fprintf(&b, "Шагов цепочки включено: %d из 4\n", steps)
	fmt.Fprintf(&b, "• %s\n", cropProfileLine(s.Crop))
	fmt.Fprintf(&b, "• %s\n", resizeProfileLine(s.Resize))
	if s.Normalize.Enabled {
		fmt.Fprintf(&b, "• Нормализация: сила %s", formatFloat(s.Normalize.Strength))
		if s.Normalize.AutoLevels {
			b.WriteString(", автоуровни")
		}
		if s.Normalize.WhiteBalance {
			b.WriteString(", баланс белого")
		}
		b.WriteString("\n")
	}
	if s.Denoise.Enabled {
		fmt.Fprintf(&b, "• Шумоподавление: сила %s, порог %s\n", formatFloat(s.Denoise.Strength), formatFloat(s.Denoise.Range))
	}
	if s.Color.Enabled {
		fmt.Fprintf(&b, "• Цвет: насыщенность %s, контраст %s\n", formatFloat(s.Color.Saturation), formatFloat(s.Color.Contrast))
	}
	if s.Sharpen.Enabled {
		fmt.Fprintf(&b, "• Резкость: сила %s, порог %s\n", formatFloat(s.Sharpen.Amount), formatFloat(s.Sharpen.Threshold))
	}
	fmt.Fprintf(&b, "Порог качества: %s\n", thresholdsText(s.Quality))
	fmt.Fprintf(&b, "Профилей у пользователя: %d\n", totalProfiles)
	b.WriteString("\nНастройка и переключение профилей появятся в следующих версиях.")
	return b.String()
}

// cropProfileLine описывает настройку кадрирования для /profile.
func cropProfileLine(c processor.CropSettings) string {
	if !c.Enabled {
		return "Кадрирование: выключено"
	}
	rule := "умное по третям"
	switch c.Rule {
	case processor.CropRuleThirds:
		rule = "правило третей"
	case processor.CropRuleGolden:
		rule = "золотое сечение"
	case processor.CropRuleCenter:
		rule = "по центру"
	}
	aspect := "пропорции исходника"
	if c.Aspect != processor.CropAspectOriginal && c.Aspect != "" {
		aspect = "формат " + c.Aspect
	}
	return fmt.Sprintf("Кадрирование: %s, %s, обрезка до %s", rule, aspect, formatPercent(c.MaxTrim))
}

// resizeProfileLine описывает настройку длинной стороны для /profile.
func resizeProfileLine(r processor.ResizeSettings) string {
	if !r.Enabled {
		return "Размер: без ограничения"
	}
	return fmt.Sprintf("Размер: длинная сторона до %d px, без увеличения", r.MaxSide)
}

// formatPercent печатает долю 0..1 в процентах: 0.25 → "25%".
func formatPercent(v float64) string {
	return formatFloat(v*100) + "%"
}

// formatFloat печатает параметр без лишних нулей: 0.25, 1.03, 2.
func formatFloat(v float64) string {
	s := fmt.Sprintf("%.3f", v)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}
