package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// fileFormat — версия и структура JSON-файла хранилища.
type fileFormat struct {
	Version int                   `json:"version"`
	Users   map[string]*userState `json:"users"`
}

const fileFormatVersion = 1

// FileStore — хранилище профилей в JSON-файле с атомарной записью.
// Предназначено для одного экземпляра приложения; конкурентный доступ
// внутри процесса защищён мьютексом.
type FileStore struct {
	path string

	mu    sync.RWMutex
	users map[int64]*userState
}

// NewFileStore открывает (или создаёт при первом сохранении) файл профилей.
// Если файл существует, он читается сразу; повреждённый файл — ошибка.
func NewFileStore(path string) (*FileStore, error) {
	if path == "" {
		return nil, errors.New("profile: пустой путь к файлу профилей")
	}
	s := &FileStore{path: path, users: make(map[int64]*userState)}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *FileStore) load() error {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("profile: чтение %s: %w", s.path, err)
	}
	if len(data) == 0 {
		return nil
	}

	var ff fileFormat
	if err := json.Unmarshal(data, &ff); err != nil {
		return fmt.Errorf("profile: разбор %s: %w", s.path, err)
	}
	if ff.Version > fileFormatVersion {
		return fmt.Errorf("profile: версия файла %d новее поддерживаемой %d", ff.Version, fileFormatVersion)
	}
	s.users = make(map[int64]*userState, len(ff.Users))
	for key, u := range ff.Users {
		userID, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			return fmt.Errorf("profile: некорректный идентификатор пользователя %q", key)
		}
		if u == nil {
			continue
		}
		if u.Profiles == nil {
			u.Profiles = make(map[string]Profile)
		}
		// Отсутствующие в документе профиля настройки уже заполнены
		// значениями по умолчанию при декодировании (Profile.UnmarshalJSON
		// и Settings.UnmarshalJSON); Clamp приводит размеры в допустимые
		// диапазоны для документов, записанных старыми версиями.
		for id, p := range u.Profiles {
			p.Settings = p.Settings.Clamp()
			u.Profiles[id] = p
		}
		s.users[userID] = u
	}
	return nil
}

// saveLocked сериализует состояние в файл. Вызывается под s.mu (Lock).
func (s *FileStore) saveLocked() error {
	ff := fileFormat{Version: fileFormatVersion, Users: make(map[string]*userState, len(s.users))}
	for userID, u := range s.users {
		ff.Users[strconv.FormatInt(userID, 10)] = u
	}
	data, err := json.MarshalIndent(ff, "", "  ")
	if err != nil {
		return fmt.Errorf("profile: сериализация: %w", err)
	}
	data = append(data, '\n')

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("profile: создание каталога %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".profiles-*.tmp")
	if err != nil {
		return fmt.Errorf("profile: временный файл: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("profile: запись %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("profile: закрытие %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("profile: сохранение %s: %w", s.path, err)
	}
	return nil
}

// mutate выполняет изменение состояния под блокировкой и сохраняет файл.
// При ошибке сохранения состояние откатывается к копии до изменения.
func (s *FileStore) mutate(fn func(users map[int64]*userState) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	backup := make(map[int64]*userState, len(s.users))
	for k, v := range s.users {
		backup[k] = v.clone()
	}
	if err := fn(s.users); err != nil {
		return err
	}
	if err := s.saveLocked(); err != nil {
		s.users = backup
		return err
	}
	return nil
}

func (s *FileStore) List(_ context.Context, userID int64) ([]Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	u := s.users[userID]
	if u == nil {
		return []Profile{}, nil
	}
	out := make([]Profile, 0, len(u.Profiles))
	for _, p := range u.Profiles {
		out = append(out, p)
	}
	sortProfiles(out)
	return out, nil
}

func (s *FileStore) Get(_ context.Context, userID int64, profileID string) (Profile, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	u := s.users[userID]
	if u == nil {
		return Profile{}, ErrNotFound
	}
	p, ok := u.Profiles[profileID]
	if !ok {
		return Profile{}, ErrNotFound
	}
	return p, nil
}

func (s *FileStore) Put(_ context.Context, p Profile) error {
	return s.mutate(func(users map[int64]*userState) error {
		u := users[p.UserID]
		if u == nil {
			u = &userState{Profiles: make(map[string]Profile)}
			users[p.UserID] = u
		}
		u.Profiles[p.ID] = p
		return nil
	})
}

func (s *FileStore) Delete(_ context.Context, userID int64, profileID string) error {
	return s.mutate(func(users map[int64]*userState) error {
		u := users[userID]
		if u == nil {
			return ErrNotFound
		}
		if _, ok := u.Profiles[profileID]; !ok {
			return ErrNotFound
		}
		delete(u.Profiles, profileID)
		return nil
	})
}

func (s *FileStore) ActiveID(_ context.Context, userID int64) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	u := s.users[userID]
	if u == nil {
		return "", nil
	}
	return u.ActiveID, nil
}

func (s *FileStore) SetActiveID(_ context.Context, userID int64, profileID string) error {
	return s.mutate(func(users map[int64]*userState) error {
		u := users[userID]
		if u == nil {
			u = &userState{Profiles: make(map[string]Profile)}
			users[userID] = u
		}
		u.ActiveID = profileID
		return nil
	})
}
