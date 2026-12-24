// Package batch — прикладной слой пакетной обработки: получает активный
// профиль пользователя, обрабатывает файлы с ограничением параллелизма,
// сохраняет порядок результатов и считает сводку по пакету.
package batch

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/photoqualy/photoqualy/internal/processor"
	"github.com/photoqualy/photoqualy/internal/profile"
	"github.com/photoqualy/photoqualy/internal/quality"
)

// Input — исходный файл пакета.
type Input struct {
	// Name — исходное имя файла (для документов Telegram) или синтетическое
	// имя для фото; из него получается имя выходного PNG.
	Name string
	Data []byte
}

// Item — результат обработки одного файла.
type Item struct {
	InputName  string
	OutputName string
	Data       []byte // PNG
	Width      int
	Height     int
	Metrics    quality.Metrics
	Gate       processor.Gate
	Duration   time.Duration
	Err        error
}

// OK сообщает, что файл успешно обработан.
func (it Item) OK() bool { return it.Err == nil && len(it.Data) > 0 }

// Result — результат выполнения пакета. Items идут в порядке входных файлов.
type Result struct {
	Profile  profile.Profile
	Items    []Item
	Duration time.Duration
}

// Summary — агрегированные показатели по пакету.
type Summary struct {
	Total         int
	Succeeded     int
	Failed        int
	GatePassed    int
	AvgPSNR       float64
	AvgSSIM       float64
	AvgDeltaE     float64
	AverageTime   time.Duration
	TotalDuration time.Duration
}

// Summarize считает сводку по успешно обработанным файлам.
func (r Result) Summarize() Summary {
	s := Summary{Total: len(r.Items), TotalDuration: r.Duration}
	var psnr, ssim, de float64
	var dur time.Duration
	for _, it := range r.Items {
		if !it.OK() {
			s.Failed++
			continue
		}
		s.Succeeded++
		if it.Gate.Passed {
			s.GatePassed++
		}
		psnr += it.Metrics.PSNR
		ssim += it.Metrics.SSIM
		de += it.Metrics.DeltaE
		dur += it.Duration
	}
	if s.Succeeded > 0 {
		n := float64(s.Succeeded)
		s.AvgPSNR = psnr / n
		s.AvgSSIM = ssim / n
		s.AvgDeltaE = de / n
		s.AverageTime = dur / time.Duration(s.Succeeded)
	}
	return s
}

// Processor — зависимость от движка обработки (интерфейс для тестов).
type Processor interface {
	Process(ctx context.Context, data []byte, settings processor.Settings) (processor.Result, error)
}

// Service выполняет пакетную обработку для пользователя.
type Service struct {
	proc     Processor
	profiles *profile.Service
	workers  int
}

// NewService создаёт сервис пакетной обработки. workers — максимум
// одновременно обрабатываемых изображений (минимум 1).
func NewService(proc Processor, profiles *profile.Service, workers int) *Service {
	if workers < 1 {
		workers = 1
	}
	return &Service{proc: proc, profiles: profiles, workers: workers}
}

// Run обрабатывает входные файлы настройками активного профиля пользователя.
// Ошибка возвращается только если не удалось получить профиль или отменён
// контекст до начала работы; ошибки отдельных файлов лежат в Item.Err.
func (s *Service) Run(ctx context.Context, userID int64, inputs []Input) (Result, error) {
	start := time.Now()
	prof, err := s.profiles.Active(ctx, userID)
	if err != nil {
		return Result{}, fmt.Errorf("получение активного профиля: %w", err)
	}

	names := OutputNames(inputs)
	items := make([]Item, len(inputs))
	sem := make(chan struct{}, s.workers)
	var wg sync.WaitGroup

	for i := range inputs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				items[i] = Item{InputName: inputs[i].Name, OutputName: names[i], Err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			items[i] = s.processOne(ctx, inputs[i], names[i], prof.Settings)
		}(i)
	}
	wg.Wait()

	return Result{Profile: prof, Items: items, Duration: time.Since(start)}, nil
}

func (s *Service) processOne(ctx context.Context, in Input, outName string, settings processor.Settings) Item {
	item := Item{InputName: in.Name, OutputName: outName}
	res, err := s.proc.Process(ctx, in.Data, settings)
	if err != nil {
		item.Err = err
		return item
	}
	data, err := processor.EncodePNG(res.Image)
	if err != nil {
		item.Err = fmt.Errorf("кодирование PNG: %w", err)
		return item
	}
	item.Data = data
	item.Width = res.Width
	item.Height = res.Height
	item.Metrics = res.Metrics
	item.Gate = res.Gate
	item.Duration = res.Duration
	return item
}

// OutputNames строит уникальные имена PNG для входных файлов в порядке входа.
// Имя = имя исходного файла без расширения + ".png"; при совпадении имён
// добавляется суффикс _2, _3 и т.д.
func OutputNames(inputs []Input) []string {
	names := make([]string, len(inputs))
	used := make(map[string]bool, len(inputs))
	for i, in := range inputs {
		name := outputName(in.Name)
		if used[strings.ToLower(name)] {
			stem := strings.TrimSuffix(name, ".png")
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s_%d.png", stem, n)
				if !used[strings.ToLower(candidate)] {
					name = candidate
					break
				}
			}
		}
		used[strings.ToLower(name)] = true
		names[i] = name
	}
	return names
}

func outputName(input string) string {
	// Имя из Telegram может содержать любые символы и разделители путей.
	base := filepath.Base(strings.ReplaceAll(input, "\\", "/"))
	ext := filepath.Ext(base)
	stem := sanitizeStem(strings.TrimSuffix(base, ext))
	if stem == "" {
		stem = "image"
	}
	return stem + ".png"
}

func sanitizeStem(stem string) string {
	var b strings.Builder
	for _, r := range stem {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' ||
			r == '<' || r == '>' || r == '|' || r == 0:
			b.WriteRune('_')
		case unicode.IsControl(r):
			// управляющие символы отбрасываем
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(strings.TrimSpace(b.String()), ". ")
	// Ограничиваем длину основы имени, чтобы не упереться в лимиты Telegram.
	const maxRunes = 100
	runes := []rune(out)
	if len(runes) > maxRunes {
		out = string(runes[:maxRunes])
	}
	return out
}
