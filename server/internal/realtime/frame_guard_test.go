package realtime

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

func TestRelayFrameGuard_SkipsOversizedAndExemptsControlScopes(t *testing.T) {
	M.Reset()
	redisresilience.ResetDefaults()
	t.Cleanup(func() {
		M.Reset()
		redisresilience.ResetDefaults()
	})

	db, mock := redismock.NewClientMock()
	hub := NewHub()
	client := attachRealtimeTestClient(hub, ScopeWorkspace, "ws-1")
	relay := NewShardedStreamRelay(hub, db, db, ShardedStreamRelayConfig{
		Shards:        8,
		MaxFrameBytes: DefaultRelayMaxFrameBytes,
	})
	dwb := NewDualWriteBroadcaster(hub, relay)

	// 1. Oversized comment:created (>64 KiB) skips XADD, delivers locally, counts by event_type.
	oversizedComment := []byte(`{"type":"comment:created","payload":{"body":"` + strings.Repeat("a", 70*1024) + `"}}`)
	dwb.BroadcastToWorkspace("ws-1", oversizedComment)

	select {
	case raw := <-client.send:
		if !strings.Contains(string(raw), `"comment:created"`) {
			t.Fatalf("local client did not receive comment:created: %s", raw[:min(len(raw), 100)])
		}
	case <-time.After(time.Second):
		t.Fatal("expected local hub delivery even when Redis XADD is skipped")
	}

	// 2. Oversized issue:updated and unknown type on legacy RedisRelay also skip XADD and label accurately.
	legacyRelay := NewRedisRelayWithClientsAndConfig(hub, db, db, DefaultStreamRetentionConfig())
	oversizedIssue := []byte(`{"type":"issue:updated","payload":{"description":"` + strings.Repeat("b", 70*1024) + `"}}`)
	if err := legacyRelay.PublishWithID(ScopeWorkspace, "ws-1", "", oversizedIssue, "id-2"); err != nil {
		t.Fatalf("legacy oversized PublishWithID returned error: %v", err)
	}
	oversizedUnknown := []byte(`{"payload":"` + strings.Repeat("c", 70*1024) + `"}`)
	if err := relay.PublishWithID(ScopeWorkspace, "ws-1", "", oversizedUnknown, "id-3"); err != nil {
		t.Fatalf("sharded oversized unknown PublishWithID returned error: %v", err)
	}

	// Verify zero unexpected Redis calls happened for the 3 skipped frames.
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unexpected Redis calls for oversized skipped frames: %v", err)
	}

	counts := M.RedisOversizedFramesByType()
	if counts["comment:created"] != 1 || counts["issue:updated"] != 1 || counts["unknown"] != 1 {
		t.Fatalf("oversized counts = %v, want comment:created=1, issue:updated=1, unknown=1", counts)
	}
}

func TestRelayFrameGuard_ControlAndWecomScopesExempt(t *testing.T) {
	M.Reset()
	redisresilience.ResetDefaults()
	t.Cleanup(func() {
		M.Reset()
		redisresilience.ResetDefaults()
	})

	// Minimal RESP server that records XADD commands so we verify oversized
	// ScopeDaemonRuntime and ScopeWecomOutbound frames actually reach XADD.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	xaddCount := make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReaderSize(c, 128*1024)
				for {
					cmd, err := readTestRESPCommand(r)
					if err != nil {
						return
					}
					if len(cmd) == 0 {
						continue
					}
					switch strings.ToUpper(cmd[0]) {
					case "HELLO":
						_, _ = io.WriteString(c, "-ERR unknown command 'HELLO'\r\n")
					case "CLIENT":
						_, _ = io.WriteString(c, "+OK\r\n")
					case "XADD":
						xaddCount <- "XADD"
						_, _ = io.WriteString(c, "$3\r\n1-0\r\n")
					default:
						_, _ = io.WriteString(c, "+OK\r\n")
					}
				}
			}(conn)
		}
	}()

	rdb := redis.NewClient(&redis.Options{
		Addr:                  ln.Addr().String(),
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		ReadTimeout:           time.Second,
		WriteTimeout:          time.Second,
	})
	defer rdb.Close()

	relay := NewShardedStreamRelay(NewHub(), rdb, rdb, ShardedStreamRelayConfig{
		Shards:        8,
		MaxFrameBytes: DefaultRelayMaxFrameBytes,
	})
	relay.SetWriteBreaker(redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}))

	oversized := []byte(`{"type":"daemon:task_available","payload":"` + strings.Repeat("d", 70*1024) + `"}`)
	if !allowRelayFrameSize(ScopeDaemonRuntime, "rt-1", oversized, DefaultRelayMaxFrameBytes) {
		t.Fatal("ScopeDaemonRuntime must be exempt from relay frame limit")
	}
	if !allowRelayFrameSize(ScopeWecomOutbound, "inst-1", oversized, DefaultRelayMaxFrameBytes) {
		t.Fatal("ScopeWecomOutbound must be exempt from relay frame limit")
	}
	if err := relay.PublishWithID(ScopeDaemonRuntime, "rt-1", "", oversized, "id-daemon"); err != nil {
		t.Fatalf("exempt ScopeDaemonRuntime PublishWithID failed: %v", err)
	}
	if err := relay.PublishWithID(ScopeWecomOutbound, "inst-1", "", oversized, "id-wecom"); err != nil {
		t.Fatalf("exempt ScopeWecomOutbound PublishWithID failed: %v", err)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-xaddCount:
		case <-time.After(time.Second):
			t.Fatalf("expected XADD %d for exempt oversized frame", i+1)
		}
	}
	if len(M.RedisOversizedFramesByType()) != 0 {
		t.Fatalf("exempt scopes must not increment oversized metric, got %v", M.RedisOversizedFramesByType())
	}

	if allowRelayFrameSize(ScopeWorkspace, "ws-1", oversized, DefaultRelayMaxFrameBytes) {
		t.Fatal("ScopeWorkspace oversized frame must be blocked")
	}
	counts := M.RedisOversizedFramesByType()
	if counts["daemon:task_available"] != 1 {
		t.Fatalf("expected only non-exempt oversized frame counted, got %v", counts)
	}
}

func readTestRESPCommand(r *bufio.Reader) ([]string, error) {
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

func TestShardedRelay_DefaultsConverged(t *testing.T) {
	cfg := DefaultShardedStreamRelayConfig()
	if cfg.StreamMaxLen != 1000 {
		t.Fatalf("StreamMaxLen = %d, want 1000", cfg.StreamMaxLen)
	}
	if cfg.ReadCount != 64 {
		t.Fatalf("ReadCount = %d, want 64", cfg.ReadCount)
	}
	if cfg.MaxFrameBytes != 65536 {
		t.Fatalf("MaxFrameBytes = %d, want 65536", cfg.MaxFrameBytes)
	}
	if cfg.StreamTTLEnabled {
		t.Fatal("StreamTTLEnabled must remain false by default")
	}
}

func TestShardedRelay_WriteBreakerShortCircuitsBlackholeAndPreservesLocalDelivery(t *testing.T) {
	M.Reset()
	redisresilience.ResetDefaults()
	t.Cleanup(func() {
		M.Reset()
		redisresilience.ResetDefaults()
	})

	// Blackhole TCP listener: accepts connections and never replies.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 256)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
				}
			}(conn)
		}
	}()

	writeRDB := redis.NewClient(&redis.Options{
		Addr:                  ln.Addr().String(),
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		ReadTimeout:           3 * time.Second,
		WriteTimeout:          3 * time.Second,
		PoolTimeout:           100 * time.Millisecond,
	})
	defer writeRDB.Close()

	hub := NewHub()
	client := attachRealtimeTestClient(hub, ScopeWorkspace, "ws-blackhole")
	relay := NewShardedStreamRelay(hub, writeRDB, writeRDB, ShardedStreamRelayConfig{Shards: 8})
	breaker := redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second})
	relay.SetWriteBreaker(breaker)
	dwb := NewDualWriteBroadcaster(hub, relay)

	smallFrame, _ := json.Marshal(map[string]any{"type": "task:message", "payload": map[string]any{"content": "ok"}})

	// Trip breaker with 5 blackhole XADD timeouts — each bounded by ~200ms (never 2s/3s).
	for i := 0; i < 5; i++ {
		start := time.Now()
		err := relay.PublishWithID(ScopeWorkspace, "ws-blackhole", "", smallFrame, "evt-"+string(rune('a'+i)))
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("attempt %d: expected timeout error from blackhole Redis", i)
		}
		if elapsed > 600*time.Millisecond {
			t.Fatalf("attempt %d: blackhole XADD took %v, want bounded near 200ms", i, elapsed)
		}
	}
	if !breaker.IsOpen() {
		t.Fatal("write breaker should be open after 5 blackhole failures")
	}

	// 6th publish via DualWriteBroadcaster must deliver locally AND short-circuit XADD in <20ms.
	start := time.Now()
	dwb.BroadcastToWorkspace("ws-blackhole", smallFrame)
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("open-breaker DualWrite took %v, want <50ms", elapsed)
	}
	select {
	case raw := <-client.send:
		if !strings.Contains(string(raw), `"task:message"`) {
			t.Fatalf("unexpected local frame: %s", raw)
		}
	case <-time.After(time.Second):
		t.Fatal("local hub client did not receive message while relay write breaker was open")
	}

	// Direct PublishWithID returns ErrCircuitOpen immediately.
	if err := relay.PublishWithID(ScopeWorkspace, "ws-blackhole", "", smallFrame, "evt-open"); !errors.Is(err, redisresilience.ErrCircuitOpen) {
		t.Fatalf("open-breaker PublishWithID err = %v, want ErrCircuitOpen", err)
	}
}
