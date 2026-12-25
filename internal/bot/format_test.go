package bot

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
	"github.com/photoqualy/photoqualy/internal/quality"
)

func profileForTest() profile.Profile {
	return profile.Profile{ID: profile.DefaultID, Name: profile.DefaultName, Settings: processor.DefaultSettings()}
}

func TestFormatNumbers(t *testing.T) {
	if got := formatPSNR(math.Inf(1)); got != "∞" {
		t.Errorf("formatPSNR(+Inf) = %q", got)
	}
	if got := formatPSNR(34.84); got != "34.8" {
		t.Errorf("formatPSNR(34.84) = %q", got)
	}
	if got := formatSSIM(0.98765); got != "0.988" {
		t.Errorf("formatSSIM = %q", got)
	}
	if got := formatDeltaE(1.24); got != "1.2" {
		t.Errorf("formatDeltaE = %q", got)
	}
	cases := map[int64]string{
		0:           "0 Б",
		512:         "512 Б",
		2048:        "2 КБ",
		1536 * 1024: "1.5 МБ",
	}
	for in, want := range cases {
		if got := formatBytes(in); got != want {
			t.Errorf("formatBytes(%d) = %q, want %q", in, got, want)
		}
	}
	if got := formatLimit(20 << 20); got != "20 МБ" {
		t.Errorf("formatLimit(20MB) = %q", got)
	}
	if got := formatLimit(0); got != "без ограничений" {
		t.Errorf("formatLimit(0) = %q", got)
	}
}

func TestFormatDuration(t *testing.T) {
	cases := map[time.Duration]string{
		0:                        "0.0 с",
		420 * time.Millisecond:   "0.4 с",
		12700 * time.Millisecond: "12.7 с",
		65 * time.Second:         "1 мин 5 с",
	}
	for in, want := range cases {
		if got := formatDuration(in); got != want {
			t.Errorf("formatDuration(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestPluralFiles(t *testing.T) {
	cases := map[int]string{
		0: "файлов", 1: "файл", 2: "файла", 3: "файла", 4: "файла", 5: "файлов",
		11: "файлов", 12: "файлов", 14: "файлов", 21: "файл", 22: "файла", 25: "файлов",
		101: "файл", 111: "файлов",
	}
	for n, want := range cases {
		if got := pluralFiles(n); got != want {
			t.Errorf("pluralFiles(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestDocumentCaption(t *testing.T) {
	m := quality.Metrics{PSNR: 34.8, SSIM: 0.987, DeltaE: 1.2}
	passed := documentCaption("IMG_1.png", 6000, 4000, 29*1<<20, m, processor.Gate{Passed: true}, 1400*time.Millisecond)
	for _, want := range []string{"IMG_1.png", "6000×4000", "29.0 МБ", "PSNR 34.8 dB", "SSIM 0.987", "ΔE 1.2", "1.4 с", "✓ quality gate"} {
		if !strings.Contains(passed, want) {
			t.Errorf("подпись не содержит %q:\n%s", want, passed)
		}
	}

	failed := documentCaption("x.png", 1, 2, 100, m, processor.Gate{Passed: false, Failed: []string{"PSNR"}}, time.Second)
	if !strings.Contains(failed, "⚠ ниже порога: PSNR") {
		t.Errorf("подпись без предупреждения:\n%s", failed)
	}

	longName := strings.Repeat("я", 2000) + ".png"
	caption := documentCaption(longName, 1, 1, 1, m, processor.Gate{Passed: true}, time.Second)
	if n := len([]rune(caption)); n > maxCaptionLen {
		t.Errorf("длина подписи %d > %d", n, maxCaptionLen)
	}
}

func TestSummaryText(t *testing.T) {
	q := processor.DefaultSettings().Quality
	ok := batchSummary{Total: 3, Succeeded: 3, GatePassed: 3, AvgPSNR: 34.8, AvgSSIM: 0.987, AvgDeltaE: 1.2, TotalDuration: 4200 * time.Millisecond}
	text := summaryText(ok, "Стандартный", q, nil)
	for _, want := range []string{
		"Готово: 3 из 3 файлов · 4.2 с",
		"Профиль: «Стандартный»",
		"Среднее: PSNR 34.8 dB · SSIM 0.987 · ΔE 1.2",
		"Quality gate: 3 из 3 прошли (порог PSNR ≥ 30.0 dB, SSIM ≥ 0.950)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("итог не содержит %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Не удалось") {
		t.Errorf("успешный итог содержит список ошибок:\n%s", text)
	}

	partial := batchSummary{Total: 3, Succeeded: 2, Failed: 1, GatePassed: 1, AvgPSNR: 33, AvgSSIM: 0.97, AvgDeltaE: 1.1, TotalDuration: 2 * time.Second}
	text = summaryText(partial, "Портреты", q, []failureLine{{name: "bad.heic", reason: "формат не поддерживается"}})
	for _, want := range []string{
		"Готово: 2 из 3 файлов",
		"Quality gate: 1 из 2 прошли",
		"Не удалось:\n• bad.heic — формат не поддерживается",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("итог не содержит %q:\n%s", want, text)
		}
	}

	failures := make([]failureLine, 0, 13)
	for i := 0; i < 13; i++ {
		failures = append(failures, failureLine{name: "f.png", reason: "ошибка"})
	}
	none := batchSummary{Total: 13, Failed: 13, TotalDuration: 300 * time.Millisecond}
	text = summaryText(none, "", q, failures)
	for _, want := range []string{"Не удалось обработать ни один файл: 0 из 13 файлов", "…и ещё 3"} {
		if !strings.Contains(text, want) {
			t.Errorf("итог не содержит %q:\n%s", want, text)
		}
	}
	if n := len([]rune(text)); n > maxMessageLen {
		t.Errorf("длина итога %d > %d", n, maxMessageLen)
	}
}

func TestProfileText(t *testing.T) {
	p := profileForTest()
	text := profileText(p, 2)
	for _, want := range []string{
		"«Стандартный» (активный)",
		"4 из 4",
		"• Кадрирование: умное по третям, пропорции исходника, обрезка до 25%",
		"• Размер: длинная сторона до 4096 px, без увеличения",
		"Порог качества: PSNR ≥ 30.0 dB, SSIM ≥ 0.950",
		"Профилей у пользователя: 2",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("текст профиля не содержит %q:\n%s", want, text)
		}
	}
}

func TestProfileTextGeometryVariants(t *testing.T) {
	p := profileForTest()
	p.Settings.Crop = processor.CropSettings{Enabled: true, Aspect: processor.CropAspect4x5, Rule: processor.CropRuleGolden, MaxTrim: 0.1}
	p.Settings.Resize = processor.ResizeSettings{Enabled: true, MaxSide: 2048}
	text := profileText(p, 1)
	for _, want := range []string{
		"• Кадрирование: золотое сечение, формат 4:5, обрезка до 10%",
		"• Размер: длинная сторона до 2048 px, без увеличения",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("текст профиля не содержит %q:\n%s", want, text)
		}
	}

	p.Settings.Crop = processor.CropSettings{Enabled: false, Aspect: processor.CropAspectOriginal, Rule: processor.CropRuleAuto}
	p.Settings.Resize = processor.ResizeSettings{Enabled: false}
	text = profileText(p, 1)
	for _, want := range []string{"• Кадрирование: выключено", "• Размер: без ограничения"} {
		if !strings.Contains(text, want) {
			t.Errorf("текст профиля не содержит %q:\n%s", want, text)
		}
	}
}

func TestFormatFloat(t *testing.T) {
	cases := map[float64]string{0.25: "0.25", 1.03: "1.03", 2: "2", 0: "0", 0.008: "0.008", 1.5: "1.5"}
	for in, want := range cases {
		if got := formatFloat(in); got != want {
			t.Errorf("formatFloat(%v) = %q, want %q", in, got, want)
		}
	}
}
