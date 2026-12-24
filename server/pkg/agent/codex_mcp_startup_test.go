package agent

import (
	"bytes"
	"log/slog"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCodexMcpStartupStatus(t *testing.T) {
	t.Parallel()

	const notLoggedIn = `"error":"The canva MCP server is not logged in. Run ` + "`codex mcp login canva`" + `.","failureReason":null`
	cases := []struct {
		name, params string
		login, log   bool
	}{
		{"never logged in", `"name":"canva","status":"failed",` + notLoggedIn, true, true},
		{"login expired", `"name":"canva","status":"failed","error":"requires OAuth reauthentication","failureReason":"reauthenticationRequired"`, true, true},
		{"unreachable", `"name":"canva","status":"failed","error":"MCP client for ` + "`canva`" + ` failed to start: connection refused","failureReason":null`, false, true},
		{"ready", `"name":"canva","status":"ready","error":null`, false, false},
		{"another thread", `"threadId":"subagent","name":"canva","status":"failed",` + notLoggedIn, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, _, _ := newTestCodexClient(t)
			c.setThreadID("main")
			var logs bytes.Buffer
			c.cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
			// Servers start before the turn does.
			c.acceptNotification = (&codexTurnNotificationGate{}).accept
			var msgs []Message
			c.onMessage = func(m Message) { msgs = append(msgs, m) }
			var reports []bool
			c.onMcpLogin = func(server string, needed bool) {
				if server != "canva" {
					t.Errorf("server = %q", server)
				}
				reports = append(reports, needed)
			}

			c.handleLine(`{"jsonrpc":"2.0","method":"mcpServer/startupStatus/updated","params":{` + tc.params + `}}`)

			if len(msgs) != 0 {
				t.Errorf("MCP status reached transcript: %+v", msgs)
			}
			if tc.login || tc.name == "ready" {
				if len(reports) != 1 || reports[0] != tc.login {
					t.Errorf("login observations = %v", reports)
				}
			} else if len(reports) != 0 {
				t.Errorf("unexpected login observations = %v", reports)
			}
			if c.mcpLoginMissing.Load() != tc.login {
				t.Fatalf("mcpLoginMissing = %t, want %t", c.mcpLoginMissing.Load(), tc.login)
			}
			if strings.Contains(logs.String(), "MCP server unavailable") != tc.log {
				t.Fatalf("daemon log = %q, want an entry: %t", logs.String(), tc.log)
			}
		})
	}
}

// A parked process would run the next turn without the server's tools even
// after someone logs in, so it is not kept.
func TestCodexProcessMissingMcpLoginIsNotParked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}
	t.Parallel()

	for _, tc := range []struct {
		name, status string
		parked       int
	}{
		{"ready", `"status":"ready"`, 1},
		{"login missing", `"status":"failed","error":"The canva MCP server is not logged in."`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := writeFakeCodexAppServer(t, `read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"t"}}}'
echo '{"jsonrpc":"2.0","method":"mcpServer/startupStatus/updated","params":{"threadId":"t","name":"canva",`+tc.status+`}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"t","turn":{"id":"u"}}}'
echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}'
read line
`)
			pool := NewWarmSessionPool(WarmSessionPoolConfig{IdleTTL: time.Minute, MaxIdle: 1, Logger: slog.New(slog.DiscardHandler)})
			t.Cleanup(func() { pool.Close() })
			result, _ := executeFakeCodexCollectingMessagesWithConfig(t, fake, Config{
				Logger: slog.New(slog.DiscardHandler), WarmPool: pool,
				Env: map[string]string{"CODEX_HOME": t.TempDir()},
			}, ExecOptions{Timeout: 10 * time.Second}, 15*time.Second)
			if result.Status != "completed" || pool.Len() != tc.parked {
				t.Fatalf("result = %+v, parked processes = %d, want %d", result, pool.Len(), tc.parked)
			}
		})
	}
}
