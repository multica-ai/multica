package handler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// TelepathySignals wakes a held GET /api/telepathy/{id}/reply when a reply
// lands. A signal only says "read the row again": the waiter re-reads after
// subscribing and when its wait ends, so a lost signal costs at most one wait
// period and never a reply.
type TelepathySignals interface {
	Subscribe(id string) (<-chan struct{}, func())
	Notify(id string)
}

// localTelepathySignals delivers within one API process.
type localTelepathySignals struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{}
}

func newLocalTelepathySignals() *localTelepathySignals {
	return &localTelepathySignals{subs: map[string]map[chan struct{}]struct{}{}}
}

func (s *localTelepathySignals) Subscribe(id string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.subs[id] == nil {
		s.subs[id] = map[chan struct{}]struct{}{}
	}
	s.subs[id][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.subs[id], ch)
		if len(s.subs[id]) == 0 {
			delete(s.subs, id)
		}
	}
}

func (s *localTelepathySignals) Notify(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

const telepathySignalChannel = "mul:telepathy:reply"

// RedisTelepathySignals fans a reply out to every API replica: the reply and
// the held wait rarely land on the same one. One subscription per process
// feeds the local hub.
type RedisTelepathySignals struct {
	rdb   redis.UniversalClient
	local *localTelepathySignals
}

// NewRedisTelepathySignals starts the process's subscription; it ends with ctx.
func NewRedisTelepathySignals(ctx context.Context, rdb redis.UniversalClient) *RedisTelepathySignals {
	s := &RedisTelepathySignals{rdb: rdb, local: newLocalTelepathySignals()}
	go s.run(ctx)
	return s
}

func (s *RedisTelepathySignals) run(ctx context.Context) {
	for ctx.Err() == nil {
		sub := s.rdb.Subscribe(ctx, telepathySignalChannel)
		ch := sub.Channel()
		for msg := range ch {
			s.local.Notify(msg.Payload)
		}
		_ = sub.Close()
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

func (s *RedisTelepathySignals) Subscribe(id string) (<-chan struct{}, func()) {
	return s.local.Subscribe(id)
}

func (s *RedisTelepathySignals) Notify(id string) {
	// Waiters on this replica hear it at once; the others through Redis.
	s.local.Notify(id)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.rdb.Publish(ctx, telepathySignalChannel, id).Err(); err != nil {
		slog.Warn("telepathy signal publish failed", "telepathy_id", id, "error", err)
	}
}

var defaultTelepathySignals = newLocalTelepathySignals()

func (h *Handler) telepathySignals() TelepathySignals {
	if h.TelepathySignals != nil {
		return h.TelepathySignals
	}
	return defaultTelepathySignals
}
