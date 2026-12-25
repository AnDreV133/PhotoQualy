// Package profile хранит пользовательские профили обработки: у каждого
// пользователя может быть несколько именованных наборов параметров
// (processor.Settings), один из которых активен.
//
// Пакет не зависит от Telegram: UI настроек и переключения профилей появится
// позже и будет работать через Service.
package profile

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/photoqualy/photoqualy/internal/processor"
)

const (
	// DefaultID — идентификатор встроенного профиля по умолчанию.
	DefaultID = "default"
	// DefaultName — отображаемое имя профиля по умолчанию.
	DefaultName = "Стандартный"
	// MaxNameLength — максимальная длина названия профиля в символах.
	MaxNameLength = 64
)

var (
	// ErrNotFound — профиль не найден.
	ErrNotFound = errors.New("профиль не найден")
	// ErrCannotDeleteDefault — встроенный профиль удалить нельзя.
	ErrCannotDeleteDefault = errors.New("профиль по умолчанию удалить нельзя")
	// ErrCannotDeleteActive — нельзя удалить активный профиль.
	ErrCannotDeleteActive = errors.New("нельзя удалить активный профиль")
	// ErrInvalidName — пустое или слишком длинное название.
	ErrInvalidName = errors.New("название профиля должно быть от 1 до 64 символов")
)

// Profile — именованный набор параметров обработки, принадлежащий пользователю.
type Profile struct {
	ID        string             `json:"id"`
	UserID    int64              `json:"user_id"`
	Name      string             `json:"name"`
	Settings  processor.Settings `json:"settings"`
	CreatedAt time.Time          `json:"created_at"`
	UpdatedAt time.Time          `json:"updated_at"`
}

// UnmarshalJSON декодирует профиль поверх настроек по умолчанию: если блок
// settings отсутствует целиком или в нём нет отдельных полей, подставляются
// значения из processor.DefaultSettings() (defaults.json). Явно заданные
// поля, включая false и нули, сохраняются как есть.
func (p *Profile) UnmarshalJSON(data []byte) error {
	type plainProfile Profile
	v := plainProfile{Settings: processor.DefaultSettings()}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	*p = Profile(v)
	return nil
}

// Store — интерфейс хранилища профилей. Реализации: MemoryStore, FileStore и MongoStore.
type Store interface {
	// List возвращает профили пользователя, начиная с профиля по умолчанию.
	List(ctx context.Context, userID int64) ([]Profile, error)
	// Get возвращает профиль или ErrNotFound.
	Get(ctx context.Context, userID int64, profileID string) (Profile, error)
	// Put создаёт или обновляет профиль.
	Put(ctx context.Context, p Profile) error
	// Delete удаляет профиль или возвращает ErrNotFound.
	Delete(ctx context.Context, userID int64, profileID string) error
	// ActiveID возвращает идентификатор активного профиля или "".
	ActiveID(ctx context.Context, userID int64) (string, error)
	// SetActiveID запоминает активный профиль пользователя.
	SetActiveID(ctx context.Context, userID int64, profileID string) error
}

func validateName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if n := len([]rune(name)); n == 0 || n > MaxNameLength {
		return "", ErrInvalidName
	}
	return name, nil
}
