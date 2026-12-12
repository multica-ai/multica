package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

func TestCacheRedisClient_PoolAndTimeoutBounds(t *testing.T) {
	t.Setenv("REDIS_CACHE_POOL_SIZE", "")
	base := &redis.UniversalOptions{
		Addrs:       []string{"127.0.0.1:6379"},
		ClientName:  "multica",
		PoolSize:    64,
		ReadTimeout: 3 * time.Second,
	}

	client, poolSize := newCacheRedisClient(base, "cache")
	defer client.Close()

	opts := client.(*redis.Client).Options()
	if !opts.ContextTimeoutEnabled {
		t.Fatal("cacheRedis must enable ContextTimeoutEnabled")
	}
	// go-redis Options.init() normalizes input MaxRetries=-1 (disabled) to 0,
	// while an unset 0 defaults to 3 retries.
	if opts.MaxRetries != 0 {
		t.Fatalf("cacheRedis MaxRetries = %d, want 0 (normalized from -1)", opts.MaxRetries)
	}
	if opts.DialTimeout != 200*time.Millisecond {
		t.Fatalf("cacheRedis DialTimeout = %v, want 200ms", opts.DialTimeout)
	}
	if opts.ReadTimeout != 300*time.Millisecond {
		t.Fatalf("cacheRedis ReadTimeout = %v, want 300ms", opts.ReadTimeout)
	}
	if opts.WriteTimeout != 300*time.Millisecond {
		t.Fatalf("cacheRedis WriteTimeout = %v, want 300ms", opts.WriteTimeout)
	}
	if opts.PoolTimeout != 150*time.Millisecond {
		t.Fatalf("cacheRedis PoolTimeout = %v, want 150ms", opts.PoolTimeout)
	}
	if opts.MinIdleConns != 0 {
		t.Fatalf("cacheRedis MinIdleConns = %d, want 0", opts.MinIdleConns)
	}
	if poolSize != 16 || opts.PoolSize != 16 {
		t.Fatalf("cacheRedis PoolSize = (%d, %d), want 16 (capped from base 64)", poolSize, opts.PoolSize)
	}
	if opts.ClientName != "multica:cache" {
		t.Fatalf("cacheRedis ClientName = %q, want multica:cache", opts.ClientName)
	}
	if base.ContextTimeoutEnabled || base.MaxRetries != 0 || base.PoolSize != 64 {
		t.Fatal("newCacheRedisClient mutated base options")
	}

	// Base PoolSize smaller than 16 is preserved.
	smallBase := &redis.UniversalOptions{Addrs: []string{"127.0.0.1:6379"}, PoolSize: 8}
	smallClient, smallPool := newCacheRedisClient(smallBase, "cache")
	defer smallClient.Close()
	if smallPool != 8 || smallClient.(*redis.Client).Options().PoolSize != 8 {
		t.Fatalf("small base PoolSize = %d, want 8", smallPool)
	}

	// Env override REDIS_CACHE_POOL_SIZE takes effect.
	t.Setenv("REDIS_CACHE_POOL_SIZE", "12")
	overrideClient, overridePool := newCacheRedisClient(base, "cache")
	defer overrideClient.Close()
	if overridePool != 12 || overrideClient.(*redis.Client).Options().PoolSize != 12 {
		t.Fatalf("override PoolSize = %d, want 12", overridePool)
	}
}

func TestRelayWriteRedisClient_PreservesMaintainStreams2sBudget(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	// Start a minimal RESP server that delays every response by 350ms:
	// - maintainStreams / Ping with 2s ctx MUST succeed (proves client ReadTimeout >= 2s)
	// - PublishWithID with 200ms ctx MUST time out cleanly in ~200ms
	addr, stop := startDelayedRESPServer(t, 350*time.Millisecond)
	defer stop()

	base := &redis.UniversalOptions{
		Addrs:       []string{addr},
		ClientName:  "multica",
		ReadTimeout: 3 * time.Second,
	}
	relayWrite := newRelayWriteRedisClient(base, "realtime-write")
	defer relayWrite.Close()

	opts := relayWrite.(*redis.Client).Options()
	// go-redis Options.init() normalizes input MaxRetries=-1 (disabled) to 0.
	if !opts.ContextTimeoutEnabled || opts.MaxRetries != 0 {
		t.Fatalf("relayWrite opts: ContextTimeoutEnabled=%v MaxRetries=%d, want true/0", opts.ContextTimeoutEnabled, opts.MaxRetries)
	}
	if opts.ReadTimeout < 2*time.Second {
		t.Fatalf("relayWrite ReadTimeout = %v, must remain >= 2s for maintainStreams", opts.ReadTimeout)
	}

	// 2s maintenance-style command succeeds despite 350ms server delay.
	maintCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := relayWrite.Ping(maintCtx).Err(); err != nil {
		t.Fatalf("2s maintenance Ping failed on relayWriteRedis: %v", err)
	}

	// PublishWithID enforces its 200ms XADD deadline even though client ReadTimeout is 3s.
	relay := realtime.NewShardedStreamRelay(realtime.NewHub(), relayWrite, relayWrite, realtime.ShardedStreamRelayConfig{Shards: 1})
	relay.SetWriteBreaker(redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}))

	start := time.Now()
	err := relay.PublishWithID(realtime.ScopeWorkspace, "ws-1", "", []byte(`{"type":"task:message"}`), "evt-1")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected 200ms XADD timeout against 350ms delayed server")
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("PublishWithID took %v, expected bounded ~200ms timeout", elapsed)
	}
}

func TestStoreRedis_RateLimitFailClosedStillReturns503(t *testing.T) {
	// Closed local TCP port -> ECONNREFUSED.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	base := &redis.UniversalOptions{
		Addrs:       []string{closedAddr},
		DialTimeout: 200 * time.Millisecond,
		ReadTimeout: 200 * time.Millisecond,
		MaxRetries:  -1,
	}
	storeRedis := newNamedRedisClient(base, "store")
	defer storeRedis.Close()

	rl := middleware.RateLimitFailClosed(storeRedis, 5, time.Minute, nil)
	handler := rl(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/send-code", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("RateLimitFailClosed status = %d, want 503", rec.Code)
	}
}

// startDelayedRESPServer speaks just enough RESP2 to reply "+OK\r\n" / "+PONG\r\n"
// after delay on every command (skipping handshake delay only when needed).
func startDelayedRESPServer(t *testing.T, delay time.Duration) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen delayed RESP: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					cmd, err := readRESPCommand(r)
					if err != nil {
						return
					}
					if len(cmd) == 0 {
						continue
					}
					name := strings.ToUpper(cmd[0])
					if name == "HELLO" || name == "CLIENT" {
						// Reply immediately for connection handshake so command timing is isolated.
						if name == "HELLO" {
							_, _ = io.WriteString(c, "-ERR unknown command 'HELLO'\r\n")
						} else {
							_, _ = io.WriteString(c, "+OK\r\n")
						}
						continue
					}
					select {
					case <-done:
						return
					case <-time.After(delay):
					}
					switch name {
					case "PING":
						_, _ = io.WriteString(c, "+PONG\r\n")
					case "EXISTS":
						_, _ = io.WriteString(c, ":0\r\n")
					default:
						_, _ = io.WriteString(c, "+OK\r\n")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() {
		close(done)
		_ = ln.Close()
	}
}

func readRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if !strings.HasPrefix(hdr, "$") {
			return nil, io.ErrUnexpectedEOF
		}
		sz, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}
