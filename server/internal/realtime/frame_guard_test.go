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

	// 1. Oversized unprojected task:message (>64 KiB) skips XADD, delivers locally, counts by event_type.
	oversizedTask := []byte(`{"type":"task:message","payload":{"content":"` + strings.Repeat("a", 70*1024) + `"}}`)
	dwb.BroadcastToWorkspace("ws-1", oversizedTask)

	select {
	case raw := <-client.send:
		if !strings.Contains(string(raw), `"task:message"`) {
			t.Fatalf("local client did not receive task:message: %s", raw[:min(len(raw), 100)])
		}
	case <-time.After(time.Second):
		t.Fatal("expected local hub delivery even when Redis XADD is skipped")
	}

	// 2. Pathological (>512 KiB) comment:created on legacy RedisRelay and >64 KiB unknown type on sharded relay skip XADD.
	legacyRelay := NewRedisRelayWithClientsAndConfig(hub, db, db, DefaultStreamRetentionConfig())
	pathologicalComment := []byte(`{"type":"comment:created","payload":{"comment":{"id":"c-big","issue_id":"i-1","content":"` + strings.Repeat("b", 520*1024) + `"}}}`)
	if err := legacyRelay.PublishWithID(ScopeWorkspace, "ws-1", "", pathologicalComment, "id-2"); err != nil {
		t.Fatalf("legacy pathological PublishWithID returned error: %v", err)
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
	if counts["task:message"] != 1 || counts["comment:created"] != 1 || counts["unknown"] != 1 {
		t.Fatalf("oversized counts = %v, want task:message=1, comment:created=1, unknown=1", counts)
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
	if _, ok := prepareRelayFrame(ScopeDaemonRuntime, "rt-1", oversized, DefaultRelayMaxFrameBytes); !ok {
		t.Fatal("ScopeDaemonRuntime must be exempt from relay frame limit")
	}
	if _, ok := prepareRelayFrame(ScopeWecomOutbound, "inst-1", oversized, DefaultRelayMaxFrameBytes); !ok {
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

	if _, ok := prepareRelayFrame(ScopeWorkspace, "ws-1", oversized, DefaultRelayMaxFrameBytes); ok {
		t.Fatal("ScopeWorkspace oversized frame must be blocked")
	}
	counts := M.RedisOversizedFramesByType()
	if counts["daemon:task_available"] != 1 {
		t.Fatalf("expected only non-exempt oversized frame counted, got %v", counts)
	}
}

func TestRelayFrameGuard_PreservesSupportedFieldLimitSnapshotsAcrossReplicas(t *testing.T) {
	M.Reset()
	redisresilience.ResetDefaults()
	t.Cleanup(func() {
		M.Reset()
		redisresilience.ResetDefaults()
	})

	// Test every supported >64 KiB fieldlimit write (24,576 CJK comment, 12,288 '<'
	// JSON-escaped comment, 24,576 CJK issue description, and 65,536 CJK comment)
	// across both legacy RedisRelay and ShardedStreamRelay via DualWriteBroadcaster.
	cjkComment, err := json.Marshal(map[string]any{
		"type": "comment:created",
		"payload": map[string]any{
			"comment": map[string]any{
				"id":       "comment-cjk",
				"issue_id": "issue-1",
				"content":  strings.Repeat("界", 24576),
			},
			"issue_revision": 3,
		},
	})
	if err != nil {
		t.Fatalf("marshal cjk comment: %v", err)
	}
	escapedComment, err := json.Marshal(map[string]any{
		"type": "comment:created",
		"payload": map[string]any{
			"comment": map[string]any{
				"id":       "comment-escaped",
				"issue_id": "issue-1",
				"content":  strings.Repeat("<", 12288),
			},
			"issue_revision": 4,
		},
	})
	if err != nil {
		t.Fatalf("marshal escaped comment: %v", err)
	}
	cjkIssue, err := json.Marshal(map[string]any{
		"type": "issue:updated",
		"payload": map[string]any{
			"issue": map[string]any{
				"id":          "issue-1",
				"identifier":  "MUL-1",
				"title":       "Long CJK description",
				"description": strings.Repeat("界", 24576),
				"revision":    5,
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal cjk issue: %v", err)
	}
	maxCJKComment, err := json.Marshal(map[string]any{
		"type": "comment:updated",
		"payload": map[string]any{
			"comment": map[string]any{
				"id":       "comment-max-cjk",
				"issue_id": "issue-1",
				"content":  strings.Repeat("界", 65536),
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal max cjk comment: %v", err)
	}

	frames := []struct {
		name string
		data []byte
	}{
		{name: "cjk_comment_24576", data: cjkComment},
		{name: "escaped_comment_12288", data: escapedComment},
		{name: "cjk_issue_24576", data: cjkIssue},
		{name: "max_cjk_comment_65536", data: maxCJKComment},
	}

	// Minimal RESP server that captures XADD envelope payloads and delivers them
	// to a peer Hub using the real deliverEnvelope path.
	for _, mode := range []string{"legacy", "sharded"} {
		t.Run(mode, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			defer ln.Close()

			peerHub := NewHub()
			peerClient := attachRealtimeTestClient(peerHub, ScopeWorkspace, "ws-1")

			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer c.Close()
						r := bufio.NewReaderSize(c, 512*1024)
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
								// Parse field-value pairs from XADD args and deliver envelope to peerHub.
								vals := make(map[string]any)
								for i := 1; i < len(cmd); i++ {
									if cmd[i] == "*" && i+1 < len(cmd) {
										for j := i + 1; j+1 < len(cmd); j += 2 {
											vals[cmd[j]] = cmd[j+1]
										}
										break
									}
								}
								if ev, ok := envelopeFromXMessage(redis.XMessage{ID: "1-0", Values: vals}); ok {
									deliverEnvelope(peerHub, nil, nil, ev)
								}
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

			localHub := NewHub()
			localClient := attachRealtimeTestClient(localHub, ScopeWorkspace, "ws-1")
			var relay RelayPublisher
			if mode == "legacy" {
				r := NewRedisRelayWithClientsAndConfig(localHub, rdb, rdb, DefaultStreamRetentionConfig())
				r.SetWriteBreaker(redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}))
				relay = r
			} else {
				r := NewShardedStreamRelay(localHub, rdb, rdb, ShardedStreamRelayConfig{
					Shards:        8,
					MaxFrameBytes: DefaultRelayMaxFrameBytes,
				})
				r.SetWriteBreaker(redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second}))
				relay = r
			}
			dwb := NewDualWriteBroadcaster(localHub, relay)

			for _, tc := range frames {
				if len(tc.data) <= DefaultRelayMaxFrameBytes {
					t.Fatalf("%s fixture must exceed 64 KiB, got %d", tc.name, len(tc.data))
				}
				dwb.BroadcastToWorkspace("ws-1", tc.data)

				var localGot []byte
				select {
				case localGot = <-localClient.send:
				case <-time.After(time.Second):
					t.Fatalf("%s: local client did not receive event", tc.name)
				}
				select {
				case got := <-peerClient.send:
					if string(got) != string(localGot) {
						t.Fatalf("%s: peer received %d bytes, want identical local frame (%d bytes)", tc.name, len(got), len(localGot))
					}
				case <-time.After(time.Second):
					t.Fatalf("%s: peer replica did not receive supported >64 KiB snapshot", tc.name)
				}
			}
		})
	}

	if got := M.RedisOversizedFramesByType(); len(got) != 0 {
		t.Fatalf("supported fieldlimit snapshots must not be counted as dropped, got %v", got)
	}
}

func TestRelayFrameGuard_CompactsOversizedChatEvents(t *testing.T) {
	M.Reset()
	t.Cleanup(M.Reset)

	// Oversized chat:done compacts to invalidate-only {chat_session_id, task_id}.
	chatDone, err := json.Marshal(map[string]any{
		"type":       "chat:done",
		"actor_id":   "agent-1",
		"actor_type": "agent",
		"event_id":   "evt-done",
		"payload": map[string]any{
			"chat_session_id": "sess-1",
			"task_id":         "task-1",
			"message_id":      "msg-1",
			"content":         strings.Repeat("x", 80*1024),
			"created_at":      "2026-01-01T00:00:00Z",
		},
	})
	if err != nil {
		t.Fatalf("marshal chat:done: %v", err)
	}
	outDone, ok := prepareRelayFrame(ScopeWorkspace, "ws-1", chatDone, DefaultRelayMaxFrameBytes)
	if !ok || len(outDone) > DefaultRelayMaxFrameBytes {
		t.Fatalf("expected compacted chat:done <= 64 KiB, ok=%v len=%d", ok, len(outDone))
	}
	var parsedDone struct {
		Type    string         `json:"type"`
		EventID string         `json:"event_id"`
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(outDone, &parsedDone); err != nil {
		t.Fatalf("unmarshal compacted chat:done: %v", err)
	}
	if parsedDone.Payload["chat_session_id"] != "sess-1" || parsedDone.Payload["task_id"] != "task-1" {
		t.Fatalf("compacted chat:done lost routing ids: %+v", parsedDone.Payload)
	}
	if _, hasContent := parsedDone.Payload["content"]; hasContent {
		t.Fatal("compacted chat:done must omit inline content")
	}
	if _, hasMsgID := parsedDone.Payload["message_id"]; hasMsgID {
		t.Fatal("compacted chat:done must omit message_id")
	}

	// Oversized chat:message omits both message_id and content so Web skips empty insert.
	chatMsg, err := json.Marshal(map[string]any{
		"type":     "chat:message",
		"event_id": "evt-msg",
		"payload": map[string]any{
			"chat_session_id": "sess-1",
			"task_id":         "task-2",
			"message_id":      "msg-2",
			"role":            "user",
			"content":         strings.Repeat("y", 80*1024),
			"created_at":      "2026-01-01T00:00:01Z",
		},
	})
	if err != nil {
		t.Fatalf("marshal chat:message: %v", err)
	}
	outMsg, ok := prepareRelayFrame(ScopeWorkspace, "ws-1", chatMsg, DefaultRelayMaxFrameBytes)
	if !ok || len(outMsg) > DefaultRelayMaxFrameBytes {
		t.Fatalf("expected compacted chat:message <= 64 KiB, ok=%v len=%d", ok, len(outMsg))
	}
	var parsedMsg struct {
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal(outMsg, &parsedMsg); err != nil {
		t.Fatalf("unmarshal compacted chat:message: %v", err)
	}
	if parsedMsg.Payload["chat_session_id"] != "sess-1" || parsedMsg.Payload["role"] != "user" {
		t.Fatalf("compacted chat:message lost routing fields: %+v", parsedMsg.Payload)
	}
	if _, hasMsgID := parsedMsg.Payload["message_id"]; hasMsgID {
		t.Fatal("compacted chat:message must omit message_id to prevent empty optimistic insert")
	}
	if _, hasContent := parsedMsg.Payload["content"]; hasContent {
		t.Fatal("compacted chat:message must omit content")
	}
}

func TestRelayWriteBreaker_ControlAndWecomScopesBypassOpenBreakerAnd200msTimeout(t *testing.T) {
	M.Reset()
	redisresilience.ResetDefaults()
	t.Cleanup(func() {
		M.Reset()
		redisresilience.ResetDefaults()
	})

	// RESP server that delays replies by 350ms:
	// - workspace XADD hits 200ms timeout and opens the shared write breaker after 5 failures
	// - once the breaker is open, workspace XADD fails fast with ErrCircuitOpen
	// - ScopeWecomOutbound and ScopeDaemonRuntime STILL execute XADD and succeed (2s control budget)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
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
				r := bufio.NewReader(c)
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
						time.Sleep(350 * time.Millisecond)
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
		ReadTimeout:           3 * time.Second,
		WriteTimeout:          3 * time.Second,
	})
	defer rdb.Close()

	breaker := redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{
		FailureThreshold: 5,
		OpenDuration:     10 * time.Second,
	})
	sharded := NewShardedStreamRelay(NewHub(), rdb, rdb, ShardedStreamRelayConfig{
		Shards:        8,
		MaxFrameBytes: DefaultRelayMaxFrameBytes,
	})
	sharded.SetWriteBreaker(breaker)
	legacy := NewRedisRelayWithClientsAndConfig(NewHub(), rdb, rdb, DefaultStreamRetentionConfig())
	legacy.SetWriteBreaker(breaker)

	// Open the shared breaker with 5 workspace timeouts.
	wsFrame := []byte(`{"type":"task:message","payload":{"content":"hi"}}`)
	for i := 0; i < 5; i++ {
		if err := sharded.PublishWithID(ScopeWorkspace, "ws-1", "", wsFrame, "ws-fail-"+strconv.Itoa(i)); err == nil {
			t.Fatalf("attempt %d: expected 200ms timeout error, got nil", i+1)
		}
	}
	if !breaker.IsOpen() {
		t.Fatal("breaker should be open after 5 workspace timeouts")
	}

	// Workspace publish now fails fast with ErrCircuitOpen.
	if err := sharded.PublishWithID(ScopeWorkspace, "ws-1", "", wsFrame, "ws-open"); !errors.Is(err, redisresilience.ErrCircuitOpen) {
		t.Fatalf("workspace publish while open = %v, want ErrCircuitOpen", err)
	}

	// Control and WeCom scopes must STILL succeed on both relays despite the open breaker and 350ms latency.
	wecomFrame := []byte(`{"type":"wecom:outbound","payload":{"reply":"hello"}}`)
	daemonFrame := []byte(`{"type":"daemon:task_available","payload":{"runtime_id":"rt-1"}}`)
	if err := sharded.PublishWithID(ScopeWecomOutbound, "inst-1", "", wecomFrame, "wecom-sharded"); err != nil {
		t.Fatalf("sharded ScopeWecomOutbound failed while workspace breaker open: %v", err)
	}
	if err := legacy.PublishWithID(ScopeWecomOutbound, "inst-1", "", wecomFrame, "wecom-legacy"); err != nil {
		t.Fatalf("legacy ScopeWecomOutbound failed while workspace breaker open: %v", err)
	}
	if err := sharded.PublishWithID(ScopeDaemonRuntime, "rt-1", "", daemonFrame, "daemon-sharded"); err != nil {
		t.Fatalf("sharded ScopeDaemonRuntime failed while workspace breaker open: %v", err)
	}
	if err := legacy.PublishWithID(ScopeDaemonRuntime, "rt-1", "", daemonFrame, "daemon-legacy"); err != nil {
		t.Fatalf("legacy ScopeDaemonRuntime failed while workspace breaker open: %v", err)
	}
	if !breaker.IsOpen() {
		t.Fatal("control/channel publishes must not close workspace breaker")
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
