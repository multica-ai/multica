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

var saveClaimedScan = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
redis.call('PSETEX', KEYS[2], ARGV[2], ARGV[3])
return 1
`)

// One pending authorization per workspace/agent. Unlike a separate store per
// browser session, this also serializes retries from different API replicas.
// Redis is required in production; the map is only for isolated service tests.
type scanSessions struct {
	redis   redis.UniversalClient
	mu      sync.Mutex
	entries map[string]scanSession
	claims  map[string]string
}

func newScanSessions(rdb redis.UniversalClient) *scanSessions {
	return &scanSessions{redis: rdb, entries: make(map[string]scanSession), claims: make(map[string]string)}
}

func (t ScanTarget) key() string {
	// Redis hash tag keeps the claim and state in the same slot.
	return scanSessionPrefix + "{" + t.WorkspaceID.String() + ":" + t.AgentID.String() + "}"
}

func (s *scanSessions) get(ctx context.Context, key string) (scanSession, error) {
	if s.redis != nil {
		raw, err := s.redis.Get(ctx, key).Bytes()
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
	session, ok := s.entries[key]
	if !ok || !time.Now().Before(session.retainUntil()) {
		delete(s.entries, key)
		return scanSession{}, ErrScanSessionNotFound
	}
	return session, nil
}

// A claim is required for every state transition, including creating a new QR
// and cancelling. Store updates are fenced by the current claim token.
type scanClaim struct {
	store      *scanSessions
	key, token string
}

func (s *scanSessions) claim(ctx context.Context, key string) (*scanClaim, error) {
	token := uuid.NewString()
	if s.redis != nil {
		ok, err := s.redis.SetNX(ctx, key+":claim", token, 2*scanRequestTimeout).Result()
		if err != nil || !ok {
			return nil, err
		}
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.claims[key] != "" {
			return nil, nil
		}
		s.claims[key] = token
	}
	return &scanClaim{store: s, key: key, token: token}, nil
}

func (c *scanClaim) save(ctx context.Context, session scanSession) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ttl := time.Until(session.retainUntil())
	if ttl <= 0 {
		return ErrScanSessionNotFound
	}
	s := c.store
	if s.redis != nil {
		body, err := json.Marshal(session)
		if err != nil {
			return err
		}
		ok, err := saveClaimedScan.Run(ctx, s.redis, []string{c.key + ":claim", c.key}, c.token, ttl.Milliseconds(), body).Int()
		if err != nil {
			return err
		}
		if ok != 1 {
			return ErrScanBusy
		}
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims[c.key] != c.token {
		return ErrScanBusy
	}
	s.entries[c.key] = session
	return nil
}

func (c *scanClaim) release(ctx context.Context) {
	s := c.store
	if s.redis != nil {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = releaseScanClaim.Run(releaseCtx, s.redis, []string{c.key + ":claim"}, c.token).Err()
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims[c.key] == c.token {
		delete(s.claims, c.key)
	}
}

func (s scanSession) retainUntil() time.Time {
	if s.Status == scanPending {
		return s.ExpiresAt
	}
	return s.ExpiresAt.Add(scanResultRetention)
}
