package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const scanSessionPrefix = "multica:dingtalk:scan:"

var releaseScanClaim = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// Use the shared Redis cache in multi-replica deployments and keep the same
// lifecycle in memory for single-process self-hosted deployments.
type scanSessions struct {
	redis   redis.UniversalClient
	mu      sync.Mutex
	entries map[string]scanSession
	claims  map[string]bool
}

func newScanSessions(rdb redis.UniversalClient) *scanSessions {
	return &scanSessions{redis: rdb, entries: make(map[string]scanSession), claims: make(map[string]bool)}
}

func (s *scanSessions) create(ctx context.Context, id string, session scanSession) error {
	if s.redis != nil {
		data, err := json.Marshal(session)
		if err != nil {
			return err
		}
		return s.redis.Set(ctx, scanSessionPrefix+id, data, time.Until(session.retainUntil())).Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for key, entry := range s.entries {
		if !now.Before(entry.retainUntil()) {
			delete(s.entries, key)
		}
	}
	s.entries[id] = session
	return nil
}

func (s *scanSessions) get(ctx context.Context, id string) (scanSession, error) {
	if s.redis != nil {
		raw, err := s.redis.Get(ctx, scanSessionPrefix+id).Bytes()
		if errors.Is(err, redis.Nil) {
			return scanSession{}, ErrScanSessionNotFound
		}
		if err != nil {
			return scanSession{}, err
		}
		var session scanSession
		if err := json.Unmarshal(raw, &session); err != nil {
			return scanSession{}, err
		}
		return session, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.entries[id]
	if !ok || !time.Now().Before(session.retainUntil()) {
		delete(s.entries, id)
		return scanSession{}, ErrScanSessionNotFound
	}
	return session, nil
}

func (s *scanSessions) save(ctx context.Context, id string, session scanSession) error {
	ttl := time.Until(session.retainUntil())
	if ttl <= 0 {
		return ErrScanSessionNotFound
	}
	if s.redis != nil {
		data, err := json.Marshal(session)
		if err != nil {
			return err
		}
		ok, err := s.redis.SetXX(ctx, scanSessionPrefix+id, data, ttl).Result()
		if err == nil && !ok {
			return ErrScanSessionNotFound
		}
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.entries[id]; !ok {
		return ErrScanSessionNotFound
	}
	s.entries[id] = session
	return nil
}

func (s *scanSessions) claim(ctx context.Context, id string) (release func(), err error) {
	if s.redis != nil {
		key := scanSessionPrefix + id + ":poll"
		token := uuid.NewString()
		// The request and its database write have a shorter deadline than
		// the claim, so a dropped process can't leave a permanent lock.
		ok, err := s.redis.SetNX(ctx, key, token, 2*scanRequestTimeout).Result()
		if err != nil || !ok {
			return nil, err
		}
		return func() {
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()
			_ = releaseScanClaim.Run(releaseCtx, s.redis, []string{key}, token).Err()
		}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims[id] {
		return nil, nil
	}
	s.claims[id] = true
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.claims, id)
	}, nil
}

func (s scanSession) retainUntil() time.Time {
	return s.ExpiresAt.Add(scanResultRetention)
}
