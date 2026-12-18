package auth

import (
	"context"
	"sync"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

// fakeSessions keeps users and sessions in memory for Service tests.
type fakeSessions struct {
	mu       sync.Mutex
	users    map[uuid.UUID]model.User
	sessions map[string]model.Session // by token hash
}

func newFakeSessions() *fakeSessions {
	return &fakeSessions{users: map[uuid.UUID]model.User{}, sessions: map[string]model.Session{}}
}

func (f *fakeSessions) UpsertUser(_ context.Context, u model.User) (model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, existing := range f.users {
		if existing.OAuthProvider == u.OAuthProvider && existing.OAuthSubject == u.OAuthSubject {
			u.ID, u.CreatedAt = existing.ID, existing.CreatedAt
			break
		}
	}
	f.users[u.ID] = u
	return u, nil
}

func (f *fakeSessions) CreateSession(_ context.Context, s model.Session, hash string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[hash] = s
	return nil
}

func (f *fakeSessions) FindSession(_ context.Context, hash string) (*model.Session, *model.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[hash]
	if !ok {
		return nil, nil, nil
	}
	u := f.users[s.UserID]
	return &s, &u, nil
}

func (f *fakeSessions) DeleteSession(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for hash, s := range f.sessions {
		if s.ID == id {
			delete(f.sessions, hash)
		}
	}
	return nil
}

func (f *fakeSessions) DeleteExpiredSessions(_ context.Context, now time.Time) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var deleted int64
	for hash, s := range f.sessions {
		if !now.Before(s.ExpiresAt) {
			delete(f.sessions, hash)
			deleted++
		}
	}
	return deleted, nil
}
