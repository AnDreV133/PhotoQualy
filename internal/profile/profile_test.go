package profile

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/photoqualy/photoqualy/internal/processor"
)

func TestServiceDefaultProfileLazy(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, processor.DefaultSettings())

	before, err := store.List(ctx, 42)
	if err != nil || len(before) != 0 {
		t.Fatalf("до обращения профилей быть не должно: %v, %v", before, err)
	}

	p, err := svc.Active(ctx, 42)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if p.ID != DefaultID || p.Name != DefaultName || p.UserID != 42 {
		t.Errorf("неожиданный профиль по умолчанию: %+v", p)
	}
	if p.Settings != processor.DefaultSettings().Clamp() {
		t.Errorf("настройки по умолчанию не совпадают: %+v", p.Settings)
	}
	if p.CreatedAt.IsZero() || p.UpdatedAt.IsZero() {
		t.Error("временные метки не заполнены")
	}

	// Повторное обращение возвращает тот же профиль и не создаёт дублей.
	p2, err := svc.Active(ctx, 42)
	if err != nil || p2.ID != p.ID {
		t.Fatalf("повторный Active: %+v, %v", p2, err)
	}
	list, err := svc.List(ctx, 42)
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %v, %v", list, err)
	}
}

func TestServiceCRUD(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), processor.DefaultSettings())
	const user int64 = 7

	_, _ = svc.Active(ctx, user)

	settings := processor.DefaultSettings()
	settings.Sharpen.Amount = 0.6
	settings.Color.Saturation = 1.2

	created, err := svc.Create(ctx, user, "  Портреты  ", settings)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.Name != "Портреты" || created.ID == DefaultID || created.ID == "" {
		t.Errorf("неожиданный созданный профиль: %+v", created)
	}
	if created.Settings.Sharpen.Amount != 0.6 {
		t.Errorf("настройки не сохранены: %+v", created.Settings)
	}

	// Создание с некорректными данными.
	if _, err := svc.Create(ctx, user, "   ", settings); !errors.Is(err, ErrInvalidName) {
		t.Errorf("пустое имя: %v", err)
	}
	bad := processor.DefaultSettings()
	bad.Quality.MinSSIM = 2
	if _, err := svc.Create(ctx, user, "Плохой", bad); err == nil {
		t.Error("ожидалась ошибка валидации настроек")
	}

	// Обновление.
	settings.Sharpen.Amount = 0.9
	updated, err := svc.Update(ctx, user, created.ID, "Портреты 2026", settings)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Name != "Портреты 2026" || updated.Settings.Sharpen.Amount != 0.9 {
		t.Errorf("Update не применился: %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Error("CreatedAt изменился при обновлении")
	}

	// Переключение активного профиля.
	if err := svc.SetActive(ctx, user, created.ID); err != nil {
		t.Fatalf("SetActive: %v", err)
	}
	active, err := svc.Active(ctx, user)
	if err != nil || active.ID != created.ID {
		t.Fatalf("Active после SetActive: %+v, %v", active, err)
	}
	if active.Settings.Sharpen.Amount != 0.9 {
		t.Errorf("активный профиль вернул старые настройки: %+v", active.Settings)
	}
	if err := svc.SetActive(ctx, user, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetActive(missing) = %v", err)
	}

	// Удаление активного и дефолтного профиля запрещено.
	if err := svc.Delete(ctx, user, created.ID); !errors.Is(err, ErrCannotDeleteActive) {
		t.Errorf("удаление активного: %v", err)
	}
	if err := svc.Delete(ctx, user, DefaultID); !errors.Is(err, ErrCannotDeleteDefault) {
		t.Errorf("удаление default: %v", err)
	}
}

func TestServiceDeleteInactive(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), processor.DefaultSettings())
	const user int64 = 8
	_, _ = svc.Active(ctx, user)

	p, err := svc.Create(ctx, user, "Временный", processor.DefaultSettings())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, user, p.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc.Update(ctx, user, p.ID, "x", processor.DefaultSettings()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update удалённого: %v", err)
	}
}

func TestServiceIsolatesUsers(t *testing.T) {
	ctx := context.Background()
	svc := NewService(NewMemoryStore(), processor.DefaultSettings())

	a, _ := svc.Active(ctx, 1)
	b, _ := svc.Active(ctx, 2)
	if a.UserID != 1 || b.UserID != 2 {
		t.Fatalf("профили перепутаны: %+v %+v", a, b)
	}
	if _, err := svc.Update(ctx, 2, DefaultID, "Чужой", processor.DefaultSettings()); err != nil {
		t.Fatal(err)
	}
	a2, _ := svc.Active(ctx, 1)
	if a2.Name != DefaultName {
		t.Errorf("изменение профиля пользователя 2 затронуло пользователя 1: %+v", a2)
	}
}

func TestServiceRecoversFromMissingActive(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := NewService(store, processor.DefaultSettings())
	_, _ = svc.Active(ctx, 5)
	// Имитируем «потерянный» активный профиль.
	_ = store.SetActiveID(ctx, 5, "ghost")
	p, err := svc.Active(ctx, 5)
	if err != nil || p.ID != DefaultID {
		t.Fatalf("Active при потерянном активном профиле: %+v, %v", p, err)
	}
	activeID, _ := store.ActiveID(ctx, 5)
	if activeID != DefaultID {
		t.Errorf("ActiveID = %q, want default", activeID)
	}
}

func TestFileStorePersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "profiles.json")

	svc := NewService(mustFileStore(t, path), processor.DefaultSettings())
	const user int64 = 100
	if _, err := svc.Active(ctx, user); err != nil {
		t.Fatal(err)
	}
	settings := processor.DefaultSettings()
	settings.Sharpen.Amount = 0.5
	created, err := svc.Create(ctx, user, "Каталог", settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetActive(ctx, user, created.ID); err != nil {
		t.Fatal(err)
	}

	// «Перезапуск»: новое хранилище читает тот же файл.
	svc2 := NewService(mustFileStore(t, path), processor.DefaultSettings())
	active, err := svc2.Active(ctx, user)
	if err != nil {
		t.Fatalf("Active после перезапуска: %v", err)
	}
	if active.ID != created.ID || active.Name != "Каталог" || active.Settings.Sharpen.Amount != 0.5 {
		t.Errorf("профиль после перезапуска: %+v", active)
	}
	if !active.Settings.Crop.Enabled || !active.Settings.Resize.Enabled || active.Settings.Resize.MaxSide != processor.DefaultResizeMaxSide {
		t.Errorf("геометрия профиля после перезапуска: %+v / %+v", active.Settings.Crop, active.Settings.Resize)
	}
	list, err := svc2.List(ctx, user)
	if err != nil || len(list) != 2 || list[0].ID != DefaultID {
		t.Errorf("List после перезапуска: %+v, %v", list, err)
	}

	// Временных файлов не осталось.
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 || entries[0].Name() != "profiles.json" {
		t.Errorf("в каталоге лишние файлы: %v", entries)
	}
}

func TestFileStoreMissingSettingsFallBackToDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.json")
	legacy := `{
  "version": 1,
  "users": {
    "5": {
      "active_id": "default",
      "profiles": {
        "default": {
          "id": "default",
          "user_id": 5,
          "name": "Стандартный",
          "settings": {
            "normalize": {"enabled": true, "auto_levels": true, "white_balance": true, "strength": 0.25},
            "denoise": {"enabled": true, "strength": 0.2, "range": 0.04},
            "color": {"enabled": true, "saturation": 1.03, "contrast": 1.01},
            "sharpen": {"enabled": true, "amount": 0.25, "threshold": 0.008},
            "quality": {"min_psnr": 30, "min_ssim": 0.95}
          }
        },
        "partial": {
          "id": "partial",
          "user_id": 5,
          "name": "Частичный",
          "settings": {
            "crop": {"enabled": false, "rule": "golden"},
            "denoise": {"enabled": false}
          }
        },
        "empty": {
          "id": "empty",
          "user_id": 5,
          "name": "Без настроек"
        }
      }
    }
  }
}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	store := mustFileStore(t, path)
	ctx := context.Background()
	def := processor.DefaultSettings()

	// Старый профиль без crop/resize: отсутствующие поля берутся из defaults.json.
	p, err := store.Get(ctx, 5, DefaultID)
	if err != nil {
		t.Fatalf("Get(default): %v", err)
	}
	if p.Settings.Crop != def.Crop || p.Settings.Resize != def.Resize {
		t.Errorf("геометрия старого профиля = %+v / %+v, want defaults %+v / %+v", p.Settings.Crop, p.Settings.Resize, def.Crop, def.Resize)
	}
	if p.Settings.Normalize != def.Normalize || p.Settings.Sharpen != def.Sharpen {
		t.Errorf("настройки старого профиля потеряны: %+v", p.Settings)
	}

	// Частичный профиль: заданные поля переопределяют defaults, остальные — из defaults.
	p, err = store.Get(ctx, 5, "partial")
	if err != nil {
		t.Fatalf("Get(partial): %v", err)
	}
	if p.Settings.Crop.Enabled || p.Settings.Crop.Rule != processor.CropRuleGolden {
		t.Errorf("явные поля crop не сохранены: %+v", p.Settings.Crop)
	}
	if p.Settings.Crop.Aspect != def.Crop.Aspect || p.Settings.Crop.MaxTrim != def.Crop.MaxTrim {
		t.Errorf("незаданные поля crop = %+v, want defaults %+v", p.Settings.Crop, def.Crop)
	}
	if p.Settings.Denoise.Enabled || p.Settings.Denoise.Strength != def.Denoise.Strength || p.Settings.Denoise.Range != def.Denoise.Range {
		t.Errorf("denoise = %+v, want enabled=false и остальное из defaults %+v", p.Settings.Denoise, def.Denoise)
	}
	if p.Settings.Normalize != def.Normalize || p.Settings.Color != def.Color || p.Settings.Resize != def.Resize || p.Settings.Quality != def.Quality {
		t.Errorf("незаданные секции не заполнены defaults: %+v", p.Settings)
	}

	// Профиль без блока settings целиком получает все настройки по умолчанию.
	p, err = store.Get(ctx, 5, "empty")
	if err != nil {
		t.Fatalf("Get(empty): %v", err)
	}
	if p.Settings != def {
		t.Errorf("профиль без settings = %+v, want defaults %+v", p.Settings, def)
	}
}

func TestFileStoreErrors(t *testing.T) {
	if _, err := NewFileStore(""); err == nil {
		t.Error("ожидалась ошибка для пустого пути")
	}
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(corrupt); err == nil {
		t.Error("ожидалась ошибка для повреждённого файла")
	}
	future := filepath.Join(dir, "future.json")
	if err := os.WriteFile(future, []byte(`{"version":999,"users":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileStore(future); err == nil {
		t.Error("ожидалась ошибка для файла более новой версии")
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fs, err := NewFileStore(empty)
	if err != nil {
		t.Fatalf("пустой файл должен открываться: %v", err)
	}
	// Пустой файл без пользователей работает как чистое хранилище.
	if list, err := fs.List(context.Background(), 1); err != nil || len(list) != 0 {
		t.Errorf("List пустого хранилища: %v, %v", list, err)
	}
}

func mustFileStore(t *testing.T, path string) *FileStore {
	t.Helper()
	fs, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	return fs
}
