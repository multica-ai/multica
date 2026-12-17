package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	githubStarRelayKeyPrefix      = "mul:" + runtimePendingRedisHashTag + ":github_star:req:"
	githubStarRelayPendingPrefix  = "mul:" + runtimePendingRedisHashTag + ":github_star:pending:"
	githubStarProbeGrantKeyPrefix = "mul:" + runtimePendingRedisHashTag + ":github_star:probe:"
	githubStarRedisPopMaxRetries  = 5
	githubStarRedisWaitInterval   = 120 * time.Millisecond
)

func githubStarRelayKey(id string) string { return githubStarRelayKeyPrefix + id }
func githubStarRelayPendingKey(runtimeID string) string {
	return githubStarRelayPendingPrefix + runtimeID
}
func githubStarProbeGrantKey(token string) string { return githubStarProbeGrantKeyPrefix + token }

// RedisGithubStarRelayStore stores personal-local-daemon GitHub star relay
// requests in Redis so any API replica can enqueue, claim, complete, and wait
// on the same request. Uses the same atomic Lua ZREM+SET script and non-MULTI
// pipeline pattern as RedisLocalSkillListStore.
type RedisGithubStarRelayStore struct {
	rdb redis.UniversalClient
}

func NewRedisGithubStarRelayStore(rdb redis.UniversalClient) *RedisGithubStarRelayStore {
	return &RedisGithubStarRelayStore{rdb: rdb}
}

func (s *RedisGithubStarRelayStore) Create(ctx context.Context, userID, runtimeID, action string) (*GithubStarRelayRequest, error) {
	now := time.Now()
	req := &GithubStarRelayRequest{
		ID:        randomID(),
		UserID:    userID,
		RuntimeID: runtimeID,
		Action:    action,
		Status:    GithubStarRelayPending,
		CreatedAt: now,
		UpdatedAt: now,
	}
	data, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("marshal github star request: %w", err)
	}
	requestKey := githubStarRelayKey(req.ID)
	pendingKey := githubStarRelayPendingKey(runtimeID)
	pipe := s.rdb.Pipeline()
	pipe.Set(ctx, requestKey, data, githubStarRelayStoreRetention)
	pipe.ZAdd(ctx, pendingKey, redis.Z{
		Score:  float64(now.UnixNano()),
		Member: req.ID,
	})
	pipe.Expire(ctx, pendingKey, githubStarRelayStoreRetention*2)
	if _, err := pipe.Exec(ctx); err != nil {
		_ = s.rdb.Del(ctx, requestKey).Err()
		_ = s.rdb.ZRem(ctx, pendingKey, req.ID).Err()
		return nil, fmt.Errorf("persist github star request: %w", err)
	}
	return req, nil
}

func (s *RedisGithubStarRelayStore) Get(ctx context.Context, id string) (*GithubStarRelayRequest, error) {
	raw, err := s.rdb.Get(ctx, githubStarRelayKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get github star request: %w", err)
	}
	var req GithubStarRelayRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("decode github star request: %w", err)
	}
	if applyGithubStarRelayTimeout(&req, time.Now()) {
		_ = s.persist(ctx, &req)
	}
	return &req, nil
}

func (s *RedisGithubStarRelayStore) persist(ctx context.Context, req *GithubStarRelayRequest) error {
	data, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal github star request: %w", err)
	}
	return s.rdb.Set(ctx, githubStarRelayKey(req.ID), data, githubStarRelayStoreRetention).Err()
}

func (s *RedisGithubStarRelayStore) PopPending(ctx context.Context, runtimeID string) (*GithubStarRelayRequest, error) {
	pendingKey := githubStarRelayPendingKey(runtimeID)
	ttlSeconds := int(githubStarRelayStoreRetention / time.Second)
	for range githubStarRedisPopMaxRetries {
		ids, err := s.rdb.ZRange(ctx, pendingKey, 0, 0).Result()
		if err != nil {
			return nil, fmt.Errorf("peek pending github star request: %w", err)
		}
		if len(ids) == 0 {
			return nil, nil
		}
		id := ids[0]
		req, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if req == nil || req.Status != GithubStarRelayPending {
			_ = s.rdb.ZRem(ctx, pendingKey, id).Err()
			continue
		}
		req.Status = GithubStarRelayRunning
		req.UpdatedAt = time.Now()
		data, err := json.Marshal(req)
		if err != nil {
			return nil, fmt.Errorf("marshal claimed github star request: %w", err)
		}
		won, err := claimPendingScript.Run(ctx, s.rdb, []string{pendingKey, githubStarRelayKey(id)}, id, data, ttlSeconds).Int()
		if err != nil {
			return nil, fmt.Errorf("claim github star request: %w", err)
		}
		if won == 1 {
			return req, nil
		}
	}
	return nil, nil
}

func (s *RedisGithubStarRelayStore) Complete(ctx context.Context, id, runtimeID, starStatus string, ok bool) error {
	req, err := s.Get(ctx, id)
	if err != nil || req == nil || req.RuntimeID != runtimeID {
		return err
	}
	if req.Status == GithubStarRelayCompleted || req.Status == GithubStarRelayFailed {
		return nil
	}
	req.Status = GithubStarRelayCompleted
	req.StarStatus = starStatus
	req.OK = ok
	req.UpdatedAt = time.Now()
	return s.persist(ctx, req)
}

func (s *RedisGithubStarRelayStore) Wait(ctx context.Context, id string) (*GithubStarRelayRequest, error) {
	ticker := time.NewTicker(githubStarRedisWaitInterval)
	defer ticker.Stop()
	for {
		req, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if req == nil || req.Status == GithubStarRelayCompleted || req.Status == GithubStarRelayFailed {
			return req, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *RedisGithubStarRelayStore) SaveProbeGrant(ctx context.Context, userID, runtimeID string) (*GithubStarProbeGrant, error) {
	grant := &GithubStarProbeGrant{
		Token:     randomID(),
		UserID:    userID,
		RuntimeID: runtimeID,
		ExpiresAt: time.Now().Add(githubStarProbeGrantTTL),
	}
	data, err := json.Marshal(grant)
	if err != nil {
		return nil, fmt.Errorf("marshal github star probe grant: %w", err)
	}
	if err := s.rdb.Set(ctx, githubStarProbeGrantKey(grant.Token), data, githubStarProbeGrantTTL).Err(); err != nil {
		return nil, fmt.Errorf("persist github star probe grant: %w", err)
	}
	return grant, nil
}

func (s *RedisGithubStarRelayStore) GetProbeGrant(ctx context.Context, token string) (*GithubStarProbeGrant, error) {
	if token == "" {
		return nil, nil
	}
	raw, err := s.rdb.Get(ctx, githubStarProbeGrantKey(token)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get github star probe grant: %w", err)
	}
	var grant GithubStarProbeGrant
	if err := json.Unmarshal(raw, &grant); err != nil {
		return nil, fmt.Errorf("decode github star probe grant: %w", err)
	}
	if !grant.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return &grant, nil
}
