package profile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/photoqualy/photoqualy/internal/processor"
)

// Service — бизнес-логика профилей: гарантирует наличие профиля по умолчанию,
// валидирует настройки и сериализует изменяющие операции.
type Service struct {
	mu       sync.Mutex
	store    Store
	defaults processor.Settings
	now      func() time.Time
	newID    func() string
}

// NewService создаёт сервис профилей. defaults — настройки, с которыми
// создаётся профиль по умолчанию для нового пользователя.
func NewService(store Store, defaults processor.Settings) *Service {
	return &Service{
		store:    store,
		defaults: defaults.Clamp(),
		now:      time.Now,
		newID:    randomID,
	}
}

func randomID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand не должен падать на поддерживаемых платформах;
		// в крайнем случае используем время, чтобы ID остался уникальным.
		return fmt.Sprintf("p%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (s *Service) newProfile(userID int64, id, name string, settings processor.Settings) Profile {
	now := s.now().UTC()
	return Profile{
		ID:        id,
		UserID:    userID,
		Name:      name,
		Settings:  settings.Clamp(),
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// Active возвращает активный профиль пользователя. Если профилей ещё нет,
// создаётся и сохраняется профиль по умолчанию.
func (s *Service) Active(ctx context.Context, userID int64) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.activeLocked(ctx, userID)
}

func (s *Service) activeLocked(ctx context.Context, userID int64) (Profile, error) {
	activeID, err := s.store.ActiveID(ctx, userID)
	if err != nil {
		return Profile{}, err
	}
	if activeID != "" {
		p, err := s.store.Get(ctx, userID, activeID)
		if err == nil {
			return p, nil
		}
		if err != ErrNotFound {
			return Profile{}, err
		}
		// Активный профиль потерян (например, файл правили вручную) —
		// возвращаемся к профилю по умолчанию.
	}

	p, err := s.store.Get(ctx, userID, DefaultID)
	if err == ErrNotFound {
		p = s.newProfile(userID, DefaultID, DefaultName, s.defaults)
		if err := s.store.Put(ctx, p); err != nil {
			return Profile{}, err
		}
	} else if err != nil {
		return Profile{}, err
	}
	if err := s.store.SetActiveID(ctx, userID, DefaultID); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// List возвращает все профили пользователя (профиль по умолчанию — первым).
func (s *Service) List(ctx context.Context, userID int64) ([]Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.activeLocked(ctx, userID); err != nil {
		return nil, err
	}
	return s.store.List(ctx, userID)
}

// Create добавляет новый профиль с указанными названием и настройками.
func (s *Service) Create(ctx context.Context, userID int64, name string, settings processor.Settings) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name, err := validateName(name)
	if err != nil {
		return Profile{}, err
	}
	if err := settings.Validate(); err != nil {
		return Profile{}, err
	}
	p := s.newProfile(userID, s.newID(), name, settings)
	if err := s.store.Put(ctx, p); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Update изменяет название и настройки существующего профиля.
func (s *Service) Update(ctx context.Context, userID int64, profileID, name string, settings processor.Settings) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name, err := validateName(name)
	if err != nil {
		return Profile{}, err
	}
	if err := settings.Validate(); err != nil {
		return Profile{}, err
	}
	p, err := s.store.Get(ctx, userID, profileID)
	if err != nil {
		return Profile{}, err
	}
	p.Name = name
	p.Settings = settings.Clamp()
	p.UpdatedAt = s.now().UTC()
	if err := s.store.Put(ctx, p); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Delete удаляет профиль. Профиль по умолчанию и активный профиль удалить нельзя.
func (s *Service) Delete(ctx context.Context, userID int64, profileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if profileID == DefaultID {
		return ErrCannotDeleteDefault
	}
	activeID, err := s.store.ActiveID(ctx, userID)
	if err != nil {
		return err
	}
	if activeID == profileID {
		return ErrCannotDeleteActive
	}
	return s.store.Delete(ctx, userID, profileID)
}

// SetActive делает профиль активным.
func (s *Service) SetActive(ctx context.Context, userID int64, profileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.store.Get(ctx, userID, profileID); err != nil {
		return err
	}
	return s.store.SetActiveID(ctx, userID, profileID)
}
