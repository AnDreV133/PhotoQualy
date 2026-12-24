package profile

import (
	"context"
	"sort"
	"sync"
)

// userState — профили и активный профиль одного пользователя.
type userState struct {
	ActiveID string             `json:"active_id,omitempty"`
	Profiles map[string]Profile `json:"profiles"`
}

func (u *userState) clone() *userState {
	if u == nil {
		return &userState{Profiles: map[string]Profile{}}
	}
	cp := &userState{ActiveID: u.ActiveID, Profiles: make(map[string]Profile, len(u.Profiles))}
	for id, p := range u.Profiles {
		cp.Profiles[id] = p
	}
	return cp
}

// MemoryStore — потокобезопасное хранилище профилей в памяти.
type MemoryStore struct {
	mu    sync.RWMutex
	users map[int64]*userState
}

// NewMemoryStore создаёт пустое хранилище в памяти.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{users: make(map[int64]*userState)}
}

func (s *MemoryStore) user(userID int64) *userState {
	u := s.users[userID]
	if u == nil {
		u = &userState{Profiles: make(map[string]Profile)}
		s.users[userID] = u
	}
	return u
}

func (s *MemoryStore) List(_ context.Context, userID int64) ([]Profile, error) {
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

func (s *MemoryStore) Get(_ context.Context, userID int64, profileID string) (Profile, error) {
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

func (s *MemoryStore) Put(_ context.Context, p Profile) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.user(p.UserID).Profiles[p.ID] = p
	return nil
}

func (s *MemoryStore) Delete(_ context.Context, userID int64, profileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	if u == nil {
		return ErrNotFound
	}
	if _, ok := u.Profiles[profileID]; !ok {
		return ErrNotFound
	}
	delete(u.Profiles, profileID)
	return nil
}

func (s *MemoryStore) ActiveID(_ context.Context, userID int64) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	u := s.users[userID]
	if u == nil {
		return "", nil
	}
	return u.ActiveID, nil
}

func (s *MemoryStore) SetActiveID(_ context.Context, userID int64, profileID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.user(userID).ActiveID = profileID
	return nil
}

// sortProfiles упорядочивает профили детерминированно: default первым,
// остальные — по времени создания, затем по ID.
func sortProfiles(profiles []Profile) {
	sort.Slice(profiles, func(i, j int) bool {
		a, b := profiles[i], profiles[j]
		if (a.ID == DefaultID) != (b.ID == DefaultID) {
			return a.ID == DefaultID
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
}
