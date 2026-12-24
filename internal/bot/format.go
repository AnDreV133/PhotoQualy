package bot

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/quality"
)

const (
	maxCaptionLen = 1024
	maxMessageLen = 4000 // запас до лимита Telegram в 4096 символов
)

// formatPSNR печатает PSNR; для идентичных изображений (PSNR = +Inf) — «∞».
func formatPSNR(v float64) string {
	if math.IsInf(v, 1) {
		return "∞"
	}
	if math.IsNaN(v) {
		return "—"
	}
	return fmt.Sprintf("%.1f", v)
}

func formatSSIM(v float64) string {
	if math.IsNaN(v) {
		return "—"
	}
	return fmt.Sprintf("%.3f", v)
}

func formatDeltaE(v float64) string {
	if math.IsNaN(v) {
		return "—"
	}
	return fmt.Sprintf("%.1f", v)
}

// formatBytes печатает размер файла в человекочитаемом виде.
func formatBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f МБ", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f КБ", float64(n)/(1<<10))
	case n < 0:
		return "0 Б"
	default:
		return fmt.Sprintf("%d Б", n)
	}
}

// formatLimit печатает лимит размера (например, «20 МБ»).
func formatLimit(n int64) string {
	if n <= 0 {
		return "без ограничений"
	}
	if n%(1<<20) == 0 {
		return fmt.Sprintf("%d МБ", n>>20)
	}
	return formatBytes(n)
}

// formatDuration печатает длительность: «0.4 с», «12.7 с», «1 мин 5 с».
func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%.1f с", d.Seconds())
	}
	total := int(d.Round(time.Second).Seconds())
	return fmt.Sprintf("%d мин %d с", total/60, total%60)
}

// pluralFiles согласует слово «файл» с числом.
func pluralFiles(n int) string {
	n = absInt(n) % 100
	if n >= 11 && n <= 14 {
		return "файлов"
	}
	switch n % 10 {
	case 1:
		return "файл"
	case 2, 3, 4:
		return "файла"
	default:
		return "файлов"
	}
}

// pluralFilesGenitive согласует «файл» в родительном падеже: «до 1 файла»,
// «из 3 файлов», «из 21 файла».
func pluralFilesGenitive(n int) string {
	n = absInt(n) % 100
	if n%10 == 1 && n != 11 {
		return "файла"
	}
	return "файлов"
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// documentCaption формирует подпись к отправляемому PNG.
func documentCaption(name string, width, height int, sizeBytes int, m quality.Metrics, gate processor.Gate, d time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%d×%d · %s\n", name, width, height, formatBytes(int64(sizeBytes)))
	fmt.Fprintf(&b, "PSNR %s dB · SSIM %s · ΔE %s · %s\n",
		formatPSNR(m.PSNR), formatSSIM(m.SSIM), formatDeltaE(m.DeltaE), formatDuration(d))
	if gate.Passed {
		b.WriteString("✓ quality gate пройден")
	} else {
		fmt.Fprintf(&b, "⚠ ниже порога: %s", strings.Join(gate.Failed, ", "))
	}
	caption := b.String()
	if runes := []rune(caption); len(runes) > maxCaptionLen {
		caption = string(runes[:maxCaptionLen-1]) + "…"
	}
	return caption
}

// failureLine — строка списка ошибок в итоговом сообщении.
type failureLine struct {
	name   string
	reason string
}

// batchSummary — итоговые показатели пакета для сообщения пользователю.
type batchSummary struct {
	Total         int
	Succeeded     int
	Failed        int
	GatePassed    int
	AvgPSNR       float64
	AvgSSIM       float64
	AvgDeltaE     float64
	TotalDuration time.Duration
}

// thresholdsText печатает пороги quality gate.
func thresholdsText(q processor.QualitySettings) string {
	return fmt.Sprintf("PSNR ≥ %s dB, SSIM ≥ %s", formatPSNR(q.MinPSNR), formatSSIM(q.MinSSIM))
}

// summaryText собирает итоговое сообщение по пакету.
func summaryText(s batchSummary, profileName string, q processor.QualitySettings, failures []failureLine) string {
	if profileName == "" {
		profileName = "—"
	}
	var b strings.Builder

	if s.Succeeded > 0 {
		fmt.Fprintf(&b, "Готово: %d из %d %s · %s\n", s.Succeeded, s.Total, pluralFilesGenitive(s.Total), formatDuration(s.TotalDuration))
		fmt.Fprintf(&b, "Профиль: «%s»\n", profileName)
		fmt.Fprintf(&b, "Среднее: PSNR %s dB · SSIM %s · ΔE %s\n",
			formatPSNR(s.AvgPSNR), formatSSIM(s.AvgSSIM), formatDeltaE(s.AvgDeltaE))
		fmt.Fprintf(&b, "Quality gate: %d из %d прошли (порог %s)", s.GatePassed, s.Succeeded, thresholdsText(q))
	} else {
		fmt.Fprintf(&b, "Не удалось обработать ни один файл: 0 из %d %s · %s\n", s.Total, pluralFilesGenitive(s.Total), formatDuration(s.TotalDuration))
		fmt.Fprintf(&b, "Профиль: «%s»\n", profileName)
		b.WriteString("Проверь формат и размер файлов и попробуй ещё раз.")
	}

	if len(failures) > 0 {
		b.WriteString("\n\nНе удалось:\n")
		limit := len(failures)
		if limit > maxFailureLines {
			limit = maxFailureLines
		}
		for _, f := range failures[:limit] {
			fmt.Fprintf(&b, "• %s — %s\n", f.name, f.reason)
		}
		if rest := len(failures) - limit; rest > 0 {
			fmt.Fprintf(&b, "…и ещё %d\n", rest)
		}
	}

	text := strings.TrimRight(b.String(), "\n")
	if runes := []rune(text); len(runes) > maxMessageLen {
		text = string(runes[:maxMessageLen-1]) + "…"
	}
	return text
}
