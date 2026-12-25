package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/photoqualy/photoqualy/internal/processor"
)

func TestMongoSettingsCodec(t *testing.T) {
	custom := processor.DefaultSettings()
	custom.Crop.Enabled = false
	custom.Crop.Rule = processor.CropRuleGolden
	custom.Resize.MaxSide = 2048
	custom.Sharpen.Amount = 0.6

	raw, err := encodeMongoSettings(custom)
	if err != nil {
		t.Fatalf("encodeMongoSettings: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("настройки закодированы в пустой BSON")
	}
	got, err := decodeMongoSettings(raw)
	if err != nil {
		t.Fatalf("decodeMongoSettings: %v", err)
	}
	if got != custom {
		t.Errorf("настройки после round-trip = %+v, want %+v", got, custom)
	}
}

func TestMongoSettingsFallbackToDefaults(t *testing.T) {
	// Документ старого формата: часть полей и секций отсутствует.
	var raw bson.Raw
	partial := `{"crop":{"enabled":false,"rule":"golden"},"denoise":{"enabled":false}}`
	if err := bson.UnmarshalExtJSON([]byte(partial), false, &raw); err != nil {
		t.Fatalf("UnmarshalExtJSON: %v", err)
	}
	got, err := decodeMongoSettings(raw)
	if err != nil {
		t.Fatalf("decodeMongoSettings: %v", err)
	}
	def := processor.DefaultSettings().Clamp()
	if got.Crop.Enabled || got.Crop.Rule != processor.CropRuleGolden {
		t.Errorf("явные поля crop потеряны: %+v", got.Crop)
	}
	if got.Crop.Aspect != def.Crop.Aspect || got.Crop.MaxTrim != def.Crop.MaxTrim {
		t.Errorf("незаданные поля crop = %+v, want defaults %+v", got.Crop, def.Crop)
	}
	if got.Denoise.Enabled || got.Denoise.Strength != def.Denoise.Strength || got.Denoise.Range != def.Denoise.Range {
		t.Errorf("denoise = %+v, want enabled=false и остальное из defaults %+v", got.Denoise, def.Denoise)
	}
	if got.Normalize != def.Normalize || got.Color != def.Color ||
		got.Sharpen != def.Sharpen || got.Resize != def.Resize || got.Quality != def.Quality {
		t.Errorf("незаданные секции не заполнены defaults: %+v", got)
	}

	// Документ без блока settings целиком получает все настройки по умолчанию.
	got, err = decodeMongoSettings(nil)
	if err != nil {
		t.Fatalf("decodeMongoSettings(nil): %v", err)
	}
	if got != def {
		t.Errorf("настройки без settings = %+v, want defaults %+v", got, def)
	}
}

func TestMongoProfileDocConversion(t *testing.T) {
	created := time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)
	p := Profile{
		ID:     "portraits",
		UserID: 42,
		Name:   "Портреты",
		Settings: func() processor.Settings {
			s := processor.DefaultSettings()
			s.Color.Saturation = 1.2
			s.Crop.Enabled = false
			return s
		}(),
		CreatedAt: created,
		UpdatedAt: created.Add(time.Hour),
	}
	doc, err := profileToMongoDoc(p)
	if err != nil {
		t.Fatalf("profileToMongoDoc: %v", err)
	}
	if doc.DocID != "42:portraits" || doc.UserID != 42 || doc.ProfileID != "portraits" || doc.Name != "Портреты" {
		t.Errorf("неожиданный документ: %+v", doc)
	}
	got, err := doc.toProfile()
	if err != nil {
		t.Fatalf("toProfile: %v", err)
	}
	if got != p {
		t.Errorf("профиль после конвертации = %+v, want %+v", got, p)
	}

	// Старый документ без settings: профиль получает настройки по умолчанию.
	legacy := mongoProfileDoc{DocID: "42:legacy", UserID: 42, ProfileID: "legacy", Name: "Старый"}
	got, err = legacy.toProfile()
	if err != nil {
		t.Fatalf("legacy toProfile: %v", err)
	}
	if got.Settings != processor.DefaultSettings().Clamp() {
		t.Errorf("настройки старого профиля = %+v, want defaults", got.Settings)
	}
}

func TestNewMongoStoreValidation(t *testing.T) {
	ctx := context.Background()
	if _, err := NewMongoStore(ctx, "", "photoqualy"); err == nil {
		t.Error("ожидалась ошибка для пустого URI")
	}
	if _, err := NewMongoStore(ctx, "mongodb://127.0.0.1:27017", "  "); err == nil {
		t.Error("ожидалась ошибка для пустого имени базы")
	}

	// Недоступный сервер: конструктор должен вернуть ошибку проверки
	// соединения и закрыть клиент, а не оставлять висеть горутины драйвера.
	shortCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := NewMongoStore(shortCtx,
		"mongodb://127.0.0.1:1/?serverSelectionTimeoutMS=100&connectTimeoutMS=100", "photoqualy")
	if err == nil {
		t.Fatal("ожидалась ошибка подключения к недоступному MongoDB")
	}
}

// TestMongoStoreIntegration запускается только при заданном PQ_TEST_MONGO_URI
// (например, mongodb://127.0.0.1:27017) и работает в отдельной временной базе.
func TestMongoStoreIntegration(t *testing.T) {
	uri := os.Getenv("PQ_TEST_MONGO_URI")
	if uri == "" {
		t.Skip("PQ_TEST_MONGO_URI не задан — интеграционный тест MongoDB пропущен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	database := fmt.Sprintf("photoqualy_test_%d", time.Now().UnixNano())
	store, err := NewMongoStore(ctx, uri, database)
	if err != nil {
		t.Fatalf("NewMongoStore: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = store.profiles.Database().Drop(cleanupCtx)
		_ = store.Close(cleanupCtx)
	})

	svc := NewService(store, processor.DefaultSettings())
	const user int64 = 100
	if activeID, err := store.ActiveID(ctx, user); err != nil || activeID != "" {
		t.Fatalf("ActiveID нового пользователя = %q, %v", activeID, err)
	}
	if _, err := svc.Active(ctx, user); err != nil {
		t.Fatalf("Active: %v", err)
	}

	settings := processor.DefaultSettings()
	settings.Sharpen.Amount = 0.5
	created, err := svc.Create(ctx, user, "Каталог", settings)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := svc.SetActive(ctx, user, created.ID); err != nil {
		t.Fatalf("SetActive: %v", err)
	}

	// Второе подключение к той же базе видит сохранённое состояние.
	store2, err := NewMongoStore(ctx, uri, database)
	if err != nil {
		t.Fatalf("второй NewMongoStore: %v", err)
	}
	defer func() { _ = store2.Close(context.Background()) }()
	svc2 := NewService(store2, processor.DefaultSettings())
	active, err := svc2.Active(ctx, user)
	if err != nil {
		t.Fatalf("Active через второе подключение: %v", err)
	}
	if active.ID != created.ID || active.Name != "Каталог" || active.Settings.Sharpen.Amount != 0.5 {
		t.Errorf("профиль через второе подключение: %+v", active)
	}
	list, err := svc2.List(ctx, user)
	if err != nil || len(list) != 2 || list[0].ID != DefaultID {
		t.Errorf("List = %+v, %v", list, err)
	}

	// Активный профиль удалить нельзя; после переключения — можно.
	if err := svc2.Delete(ctx, user, created.ID); !errors.Is(err, ErrCannotDeleteActive) {
		t.Errorf("удаление активного профиля: %v", err)
	}
	if err := svc2.SetActive(ctx, user, DefaultID); err != nil {
		t.Fatalf("SetActive(default): %v", err)
	}
	if err := svc2.Delete(ctx, user, created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store2.Get(ctx, user, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get удалённого профиля: %v", err)
	}

	// Документ старого формата без части настроек читается с defaults.json.
	var raw bson.Raw
	if err := bson.UnmarshalExtJSON([]byte(`{"crop":{"enabled":false}}`), false, &raw); err != nil {
		t.Fatalf("UnmarshalExtJSON: %v", err)
	}
	legacy := mongoProfileDoc{
		DocID:     mongoProfileDocID(user, "legacy"),
		UserID:    user,
		ProfileID: "legacy",
		Name:      "Старый",
		Settings:  raw,
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}
	if _, err := store.profiles.InsertOne(ctx, legacy); err != nil {
		t.Fatalf("InsertOne legacy: %v", err)
	}
	got, err := store2.Get(ctx, user, "legacy")
	if err != nil {
		t.Fatalf("Get legacy: %v", err)
	}
	if got.Settings.Crop.Enabled || got.Settings.Crop.Aspect != processor.DefaultSettings().Crop.Aspect {
		t.Errorf("legacy профиль прочитан без fallback: %+v", got.Settings.Crop)
	}
}
