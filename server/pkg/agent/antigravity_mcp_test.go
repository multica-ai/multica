package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestAntigravityMcpServersTranslatesForAgy(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{"mcpServers":{
		"local":{"type":"stdio","command":"node","args":["server.js"],"env":{"TOKEN":"t"},"timeout":30},
		"argv":{"command":["uvx","mcp-server","--flag"]},
		"remote":{"type":"http","url":"https://example.test/mcp","headers":{"Authorization":"Bearer x"}},
		"off":{"command":"off","disabled":true},
		"disabled-by-flag":{"url":"https://example.test/off","enabled":false},
		"legacy-sse":{"type":"sse","url":"https://example.test/sse"},
		"nothing":{"env":{"A":"b"}},
		"not-an-object":"oops"
	}}`)
	servers, dropped, err := antigravityMcpServers(raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"local":  map[string]any{"command": "node", "args": []string{"server.js"}, "env": map[string]any{"TOKEN": "t"}},
		"argv":   map[string]any{"command": "uvx", "args": []string{"mcp-server", "--flag"}},
		"remote": map[string]any{"url": "https://example.test/mcp", "headers": map[string]any{"Authorization": "Bearer x"}},
	}
	if !reflect.DeepEqual(servers, want) {
		t.Fatalf("servers = %#v\nwant %#v", servers, want)
	}
	if wantDropped := []string{"legacy-sse", "not-an-object", "nothing"}; !slices.Equal(dropped, wantDropped) {
		t.Fatalf("dropped = %v, want %v", dropped, wantDropped)
	}
}

// agy expands no environment references in mcp_config.json (verified on agy
// 1.6.0: headers, url, args and env all reach the server literally), so the
// translation resolves them the way Claude Code reads the same config.
func TestAntigravityMcpServersResolvesEnvReferences(t *testing.T) {
	t.Parallel()

	env := newAntigravityMcpEnvResolver([]string{
		"MCP_TOKEN=stale",
		"MCP_HOST=mcp.example.test",
		"BIN=/opt/bin/server",
		"EMPTY=",
		"MCP_TOKEN=s3cr3t", // custom_env is appended after the daemon env
	})
	raw := json.RawMessage(`{"mcpServers":{
		"remote":{"type":"http","url":"https://${MCP_HOST}/mcp","headers":{
			"Cookie":"${MCP_TOKEN}",
			"Authorization":"Bearer ${MCP_TOKEN}",
			"X-Bare":"$MCP_TOKEN",
			"X-Unset":"${NOT_SET}",
			"X-Default":"${NOT_SET:-fallback}",
			"X-Empty":"${EMPTY:-fallback}",
			"X-Static":"plain",
			"X-Number":7
		}},
		"codex-style":{"url":"https://example.test/mcp",
			"headers":{"cookie":"${MCP_TOKEN}","X-Keep":"k"},
			"env_http_headers":{"Cookie":"MCP_TOKEN","X-Missing":"NOT_SET","X-Blank":"EMPTY"}},
		"codex-unset":{"url":"https://example.test/mcp",
			"headers":{"Cookie":"static"},
			"env_http_headers":{"Cookie":"NOT_SET"}},
		"env-only":{"url":"https://example.test/mcp","env_http_headers":{"Cookie":"MCP_TOKEN"}},
		"local":{"command":"${BIN}","args":["--token","${MCP_TOKEN}"],"env":{"TOKEN":"${MCP_TOKEN}","N":1}}
	}}`)
	servers, dropped, err := antigravityMcpServers(raw, env)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 0 {
		t.Fatalf("dropped = %v", dropped)
	}
	want := map[string]any{
		"remote": map[string]any{"url": "https://mcp.example.test/mcp", "headers": map[string]any{
			"Cookie":        "s3cr3t",
			"Authorization": "Bearer s3cr3t",
			"X-Bare":        "$MCP_TOKEN",
			"X-Unset":       "${NOT_SET}",
			"X-Default":     "fallback",
			"X-Empty":       "",
			"X-Static":      "plain",
			"X-Number":      float64(7),
		}},
		"codex-style": map[string]any{"url": "https://example.test/mcp", "headers": map[string]any{
			"Cookie": "s3cr3t",
			"X-Keep": "k",
		}},
		"codex-unset": map[string]any{"url": "https://example.test/mcp", "headers": map[string]any{"Cookie": "static"}},
		"env-only":    map[string]any{"url": "https://example.test/mcp", "headers": map[string]any{"Cookie": "s3cr3t"}},
		"local": map[string]any{
			"command": "/opt/bin/server",
			"args":    []string{"--token", "s3cr3t"},
			"env":     map[string]any{"TOKEN": "s3cr3t", "N": float64(1)},
		},
	}
	if !reflect.DeepEqual(servers, want) {
		t.Fatalf("servers = %#v\nwant %#v", servers, want)
	}
	if missing := env.missingNames(); !slices.Equal(missing, []string{"NOT_SET"}) {
		t.Fatalf("missing = %v", missing)
	}
}

// The log names only variables left unresolved in what agy receives: not one
// whose header env_http_headers replaced, and not a `${...}` that appears
// inside a resolved value, which would leak part of a credential.
func TestAntigravityMcpEnvResolverReportsOnlyUnresolvedReferences(t *testing.T) {
	t.Parallel()

	env := newAntigravityMcpEnvResolver([]string{"TOKEN=abc${private_fragment}", "REPLACEMENT=r", "BAD=line\n"})
	raw := json.RawMessage(`{"mcpServers":{"remote":{"url":"https://example.test/mcp",
		"headers":{"Cookie":"${TOKEN}","X-Replaced":"${GONE}","X-Exact":"${GONE_EXACT}","X-Static":"keep","X-Left":"${STILL_MISSING}"},
		"env_http_headers":{"x-replaced":"REPLACEMENT","X-Exact":"REPLACEMENT","X-Static":"BAD","Bad Name":"REPLACEMENT"}}}}`)
	servers, _, err := antigravityMcpServers(raw, env)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"remote": map[string]any{"url": "https://example.test/mcp", "headers": map[string]any{
		"Cookie":     "abc${private_fragment}",
		"x-replaced": "r",
		"X-Exact":    "r",
		"X-Static":   "keep",
		"X-Left":     "${STILL_MISSING}",
	}}}
	if !reflect.DeepEqual(servers, want) {
		t.Fatalf("servers = %#v\nwant %#v", servers, want)
	}
	if missing := env.missingNames(); !slices.Equal(missing, []string{"STILL_MISSING"}) {
		t.Fatalf("missing = %v", missing)
	}
	if invalid := env.invalidHeaderNames(); !slices.Equal(invalid, []string{"Bad Name", "X-Static"}) {
		t.Fatalf("invalid = %v", invalid)
	}

	var logs strings.Builder
	backend := &antigravityBackend{cfg: Config{
		Env:    map[string]string{"AGY_MCP_LOG_TOKEN": "abc${private_fragment}"},
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}}
	run, err := backend.prepareAntigravityMcp(ExecOptions{McpConfig: json.RawMessage(`{"mcpServers":{"remote":{
		"url":"https://example.test/mcp",
		"headers":{"Cookie":"${AGY_MCP_LOG_GONE}","X-Token":"${AGY_MCP_LOG_TOKEN}","X-Left":"${AGY_MCP_LOG_MISSING}"},
		"env_http_headers":{"Cookie":"AGY_MCP_LOG_TOKEN"}}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	removeAntigravityMcpDir(run.dir)
	if !strings.Contains(logs.String(), "AGY_MCP_LOG_MISSING") ||
		strings.Contains(logs.String(), "AGY_MCP_LOG_GONE") || strings.Contains(logs.String(), "private_fragment") {
		t.Fatalf("log = %s", logs.String())
	}
}

// On Windows agy sees environment names case-insensitively, so a custom_env
// `mcp_token` replaces the daemon's `MCP_TOKEN` for the reference too.
func TestAntigravityMcpEnvResolverFollowsPlatformNameCase(t *testing.T) {
	t.Parallel()

	env := newAntigravityMcpEnvResolver([]string{"MCP_TOKEN=daemon", "mcp_token=custom"})
	got := env.expand("${MCP_TOKEN}", map[string]bool{})
	want := "daemon"
	if runtime.GOOS == "windows" {
		want = "custom"
	}
	if got != want {
		t.Fatalf("expand = %q, want %q", got, want)
	}
}

func TestAntigravityMcpNameClashes(t *testing.T) {
	t.Parallel()

	const globalLabel = "~/.gemini/config/mcp_config.json"
	const workdirLabel = ".agents/mcp_config.json in the working directory"
	servers := map[string]any{"github": map[string]any{}, "docs": map[string]any{}}
	for name, tc := range map[string]struct {
		global, workdir string
		want            map[string][]string
	}{
		"missing files":             {want: map[string][]string{}},
		"empty and malformed files": {global: " ", workdir: "{not json", want: map[string][]string{}},
		"distinct names":            {global: `{"mcpServers":{"other":{"command":"x"}}}`, want: map[string][]string{}},
		"global file":               {global: `{"mcpServers":{"github":{"command":"x"}}}`, want: map[string][]string{"github": {globalLabel}}},
		"working directory file":    {workdir: `{"mcpServers":{"docs":{"command":"x"}}}`, want: map[string][]string{"docs": {workdirLabel}}},
		// Removing only one of the two would leave the server replaced.
		"both files": {
			global:  `{"mcpServers":{"github":{"command":"x"}}}`,
			workdir: `{"mcpServers":{"github":{"command":"y"},"docs":{"command":"z"}}}`,
			want:    map[string][]string{"github": {globalLabel, workdirLabel}, "docs": {workdirLabel}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			global, cwd := filepath.Join(t.TempDir(), "global.json"), t.TempDir()
			if tc.global != "" {
				if err := os.WriteFile(global, []byte(tc.global), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.workdir != "" {
				writeAntigravityWorkdirMcp(t, cwd, tc.workdir)
			}
			if got := antigravityMcpNameClashes(servers, global, cwd); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("clashes = %v, want %v", got, tc.want)
			}
		})
	}
}

func writeAntigravityWorkdirMcp(t *testing.T, cwd, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cwd, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".agents", "mcp_config.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWriteAntigravityMcpDirIsPrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}

	dir, err := writeAntigravityMcpDir(map[string]any{"probe": map[string]any{"command": "probe"}}, "agent/issue")
	if err != nil {
		t.Fatal(err)
	}
	defer removeAntigravityMcpDir(dir)
	if !strings.HasPrefix(filepath.Base(dir), antigravityMcpDirPrefix) {
		t.Fatalf("dir = %q", dir)
	}
	for path, want := range map[string]os.FileMode{
		dir:                           0o700,
		filepath.Join(dir, ".agents"): 0o700,
		antigravityMcpConfigFile(dir): 0o600,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}

	removeAntigravityMcpDir(filepath.Dir(dir)) // not a run directory; refused
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("removeAntigravityMcpDir removed a foreign path: %v", err)
	}
	removeAntigravityMcpDir(dir)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("run directory survived removal: %v", err)
	}
}

// Resuming a conversation has to pass the same --add-dir path again, or the
// provider's prompt cache misses (MUL-11997). agy also reloads the paths a
// conversation used before, so no other conversation may ever get that path.
func TestAntigravityMcpDirNameIsPerConversation(t *testing.T) {
	setTestTempDir(t, t.TempDir())
	write := func(conversationKey, token string) string {
		t.Helper()
		dir, err := writeAntigravityMcpDir(map[string]any{"probe": map[string]any{"url": token}}, conversationKey)
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}

	first := write("agent/chat_a", "first-run")
	taken := write("agent/chat_a", "name-taken")
	if taken == first {
		t.Fatalf("two live runs share %q", first)
	}
	removeAntigravityMcpDir(taken)
	if raw, err := os.ReadFile(antigravityMcpConfigFile(first)); err != nil || !strings.Contains(string(raw), "first-run") {
		t.Fatalf("second run disturbed the first one's config: %s, %v", raw, err)
	}

	removeAntigravityMcpDir(first)
	if other := write("agent/chat_b", "other-conversation"); other == first {
		t.Fatalf("another conversation got the first one's path %q", first)
	}
	resumed := write("agent/chat_a", "second-run")
	if resumed != first {
		t.Fatalf("resumed run got %q, want the first run's %q", resumed, first)
	}
	if raw, err := os.ReadFile(antigravityMcpConfigFile(resumed)); err != nil || !strings.Contains(string(raw), "second-run") {
		t.Fatalf("resumed run's config = %s, %v", raw, err)
	}

	unscoped := write("", "unscoped")
	removeAntigravityMcpDir(unscoped)
	if again := write("", "unscoped"); again == unscoped {
		t.Fatalf("runs without a conversation reuse %q", unscoped)
	}
}

func antigravityMcpConfigFile(dir string) string {
	return filepath.Join(dir, ".agents", "mcp_config.json")
}

func TestCleanupStaleAntigravityMcpDirs(t *testing.T) {
	tmp := t.TempDir()
	setTestTempDir(t, tmp)
	stale := filepath.Join(tmp, antigravityMcpDirPrefix+"123")
	other := filepath.Join(tmp, "multica-agy-log-123.log")
	if err := os.MkdirAll(filepath.Join(stale, ".agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if n := CleanupStaleAntigravityMcpDirs(); n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale dir survived: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
}

func TestBuildAntigravityArgsAddsMcpDir(t *testing.T) {
	t.Parallel()

	opts := ExecOptions{Cwd: "/work", CustomArgs: []string{"--effort", "high"}}
	opts.antigravityMcpDir = "/tmp/multica-agy-mcp-1"
	args := buildAntigravityArgs("/tmp/agy.log", time.Minute, opts, false, quietAntigravityLogger())
	tail := args[len(args)-6:]
	want := []string{"--add-dir", "/work", "--add-dir", "/tmp/multica-agy-mcp-1", "--effort", "high"}
	if !slices.Equal(tail, want) {
		t.Fatalf("args tail = %v, want %v", tail, want)
	}
}

func TestAntigravityMcpStillConnecting(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "agy.log")
	if got := antigravityMcpStillConnecting(logPath); got != "" {
		t.Fatalf("missing log = %q", got)
	}
	log := "W1216 10:00:10.000000 1 mcp.go:1] MCP: 2 server(s) still connecting after 10s: probe, slow\n" +
		"W1216 10:00:30.000000 1 mcp.go:1] MCP: 1 server(s) still connecting after 30s: slow\n"
	if err := os.WriteFile(logPath, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "agy was still waiting for MCP server(s) to connect after 30s: slow"
	if got := antigravityMcpStillConnecting(logPath); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// fakeAgyMcpRecorderScript records the stdin prompt frame and copies the
// mcp_config.json of every --add-dir directory into out, so a test can see
// what agy would have loaded after the run directory is gone.
func fakeAgyMcpRecorderScript(out string) string {
	return `#!/bin/sh
out='` + out + `'
prev=""
for arg in "$@"; do
  if [ "$prev" = "--add-dir" ]; then
    printf '%s\n' "$arg" >> "$out/add-dirs"
    if [ -f "$arg/.agents/mcp_config.json" ]; then cp "$arg/.agents/mcp_config.json" "$out/mcp_config.json"; fi
  fi
  prev="$arg"
done
cat > "$out/prompt"
printf '%s\n' '{"event":"result","result":{"conversation_id":"5c2a1f8e-5b6f-4a51-9f0e-0f4f3b0d8a11","status":"SUCCESS","response":"ok"}}'
exit 0
`
}

// recordedPrompt decodes the stream-json user frame the recorder saved.
func recordedPrompt(t *testing.T, out string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(out, "prompt"))
	if err != nil {
		t.Fatal(err)
	}
	var frame struct{ Message struct{ Content string } }
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("stdin prompt = %q: %v", raw, err)
	}
	return frame.Message.Content
}

func runFakeAntigravityMcp(t *testing.T, cfg Config, opts ExecOptions) (Result, string) {
	t.Helper()
	out := t.TempDir()
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMcpRecorderScript(out)))
	cfg.ExecutablePath = fakePath
	cfg.Logger = quietAntigravityLogger()
	backend, err := New("antigravity", cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "do the task", opts)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	drained := make(chan string, 1)
	go func() {
		var notices strings.Builder
		for msg := range session.Messages {
			if msg.Type == MessageNotice {
				notices.WriteString(msg.Content)
			}
		}
		drained <- notices.String()
	}()
	select {
	case result := <-session.Result:
		if err := os.WriteFile(filepath.Join(out, "notices"), []byte(<-drained), 0o600); err != nil {
			t.Fatal(err)
		}
		return result, out
	case <-ctx.Done():
		t.Fatal("timeout waiting for result")
		return Result{}, ""
	}
}

func TestAntigravityBackendDeliversManagedMcp(t *testing.T) {
	redirectAntigravityHome(t)
	cwd := t.TempDir()
	result, out := runFakeAntigravityMcp(t,
		Config{BuiltinRuntime: true, CLIVersion: "1.5.31"},
		ExecOptions{Cwd: cwd, McpConfig: json.RawMessage(`{"mcpServers":{
			"multica_apps":{"type":"http","url":"http://127.0.0.1:9/mcp","headers":{"Authorization":"Bearer t"}},
			"legacy":{"type":"sse","url":"https://example.test/sse"}
		}}`)},
	)
	if result.Status != "completed" {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}

	delivered, err := os.ReadFile(filepath.Join(out, "mcp_config.json"))
	if err != nil {
		t.Fatalf("agy got no mcp_config.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(delivered, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"mcpServers": map[string]any{
		"multica_apps": map[string]any{"url": "http://127.0.0.1:9/mcp", "headers": map[string]any{"Authorization": "Bearer t"}},
	}}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("delivered = %s", delivered)
	}

	addDirs, _ := os.ReadFile(filepath.Join(out, "add-dirs"))
	dirs := strings.Fields(string(addDirs))
	if len(dirs) != 2 || dirs[0] != filepath.Clean(cwd) || !strings.HasPrefix(filepath.Base(dirs[1]), antigravityMcpDirPrefix) {
		t.Fatalf("--add-dir values = %v", dirs)
	}
	if _, err := os.Stat(dirs[1]); !os.IsNotExist(err) {
		t.Fatalf("run MCP directory survived the run: %v", err)
	}
	if entries, _ := os.ReadDir(cwd); len(entries) != 0 {
		t.Fatalf("working directory was touched: %v", entries)
	}

	if prompt := recordedPrompt(t, out); !strings.HasPrefix(prompt, "do the task") || !strings.Contains(prompt, "could not load these MCP servers in this run: `legacy`") {
		t.Fatalf("prompt = %q", prompt)
	}
}

// The managed file resolves references from the environment agy itself gets:
// the daemon's, with the agent's custom_env (Config.Env) on top.
func TestAntigravityBackendResolvesMcpEnvFromRunEnv(t *testing.T) {
	redirectAntigravityHome(t)
	t.Setenv("AGY_MCP_TEST_DAEMON_VAR", "from-daemon")
	t.Setenv("AGY_MCP_TEST_TOKEN", "overridden")
	result, out := runFakeAntigravityMcp(t,
		Config{BuiltinRuntime: true, CLIVersion: "1.5.31", Env: map[string]string{"AGY_MCP_TEST_TOKEN": "from-custom-env"}},
		ExecOptions{Cwd: t.TempDir(), McpConfig: json.RawMessage(`{"mcpServers":{
			"ship":{"type":"http","url":"http://127.0.0.1:9/mcp",
				"headers":{"Cookie":"${AGY_MCP_TEST_TOKEN}","X-Daemon":"${AGY_MCP_TEST_DAEMON_VAR}"},
				"env_http_headers":{"Authorization":"AGY_MCP_TEST_TOKEN"}}
		}}`)},
	)
	if result.Status != "completed" {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	delivered, err := os.ReadFile(filepath.Join(out, "mcp_config.json"))
	if err != nil {
		t.Fatalf("agy got no mcp_config.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(delivered, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"mcpServers": map[string]any{
		"ship": map[string]any{"url": "http://127.0.0.1:9/mcp", "headers": map[string]any{
			"Cookie":        "from-custom-env",
			"X-Daemon":      "from-daemon",
			"Authorization": "from-custom-env",
		}},
	}}
	if !reflect.DeepEqual(doc, want) {
		t.Fatalf("delivered = %s", delivered)
	}
}

func TestAntigravityBackendWithoutManagedMcpAddsNothing(t *testing.T) {
	redirectAntigravityHome(t)
	for name, raw := range map[string]json.RawMessage{
		"no config":    nil,
		"empty set":    json.RawMessage(`{"mcpServers":{}}`),
		"all disabled": json.RawMessage(`{"mcpServers":{"off":{"command":"x","disabled":true}}}`),
	} {
		t.Run(name, func(t *testing.T) {
			// An old agy is fine as long as nothing has to be loaded.
			result, out := runFakeAntigravityMcp(t,
				Config{BuiltinRuntime: true, CLIVersion: "1.5.0"},
				ExecOptions{Cwd: t.TempDir(), McpConfig: raw},
			)
			if result.Status != "completed" {
				t.Fatalf("status = %q, error = %q", result.Status, result.Error)
			}
			addDirs, _ := os.ReadFile(filepath.Join(out, "add-dirs"))
			if n := len(strings.Fields(string(addDirs))); n != 1 {
				t.Fatalf("--add-dir count = %d, want only the working directory", n)
			}
			if prompt := recordedPrompt(t, out); prompt != "do the task" {
				t.Fatalf("prompt = %q", prompt)
			}
		})
	}
}

// A server the user configured in Multica as well as for Antigravity must not
// stop the run: agy uses its own entry, the rest is delivered, and both the
// transcript and the prompt say so (MUL-11543).
func TestAntigravityBackendContinuesWhenItsOwnEntryWins(t *testing.T) {
	home := redirectAntigravityHome(t)
	if err := os.WriteFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		[]byte(`{"mcpServers":{"github":{"command":"local-github","env":{"TOKEN":"local-secret"}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	writeAntigravityWorkdirMcp(t, cwd, `{"mcpServers":{"github":{"command":"repo-github"}}}`)
	const clash = "`github` (~/.gemini/config/mcp_config.json and .agents/mcp_config.json in the working directory)"

	for _, tc := range []struct {
		name, version, config, delivered string
	}{
		{
			name: "other servers are still delivered", version: "1.5.31",
			config:    `{"mcpServers":{"github":{"command":"managed-github"},"docs":{"command":"docs-mcp"}}}`,
			delivered: `{"mcpServers":{"docs":{"command":"docs-mcp"}}}`,
		},
		// Nothing is left to load, so the version floor does not apply.
		{name: "nothing left to deliver", version: "1.5.0", config: `{"mcpServers":{"github":{"command":"managed-github"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, out := runFakeAntigravityMcp(t,
				Config{BuiltinRuntime: true, CLIVersion: tc.version},
				ExecOptions{Cwd: cwd, McpConfig: json.RawMessage(tc.config), InjectedMcpServers: []string{"multica_apps"}},
			)
			if result.Status != "completed" {
				t.Fatalf("status = %q, error = %q", result.Status, result.Error)
			}
			delivered, _ := os.ReadFile(filepath.Join(out, "mcp_config.json"))
			if tc.delivered == "" {
				addDirs, _ := os.ReadFile(filepath.Join(out, "add-dirs"))
				if n := len(strings.Fields(string(addDirs))); n != 1 {
					t.Fatalf("--add-dir count = %d, want only the working directory", n)
				}
			} else {
				var got, want any
				if err := json.Unmarshal(delivered, &got); err != nil {
					t.Fatalf("delivered = %q: %v", delivered, err)
				}
				if err := json.Unmarshal([]byte(tc.delivered), &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("delivered = %s, want %s", delivered, tc.delivered)
				}
			}
			notices, _ := os.ReadFile(filepath.Join(out, "notices"))
			prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
			for where, text := range map[string]string{"transcript": string(notices), "prompt": string(prompt)} {
				if !strings.Contains(text, clash) {
					t.Errorf("%s does not name the server and both files: %q", where, text)
				}
				if strings.Contains(text, home) || strings.Contains(text, "local-secret") {
					t.Errorf("%s leaks the local configuration: %q", where, text)
				}
			}
			if strings.Contains(result.Output, "Antigravity has its own entry") {
				t.Errorf("warning became model output: %q", result.Output)
			}
		})
	}
}

func TestAntigravityBackendRefusesManagedMcpItCannotLoad(t *testing.T) {
	home := redirectAntigravityHome(t)
	tmp := t.TempDir()
	setTestTempDir(t, tmp)
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\necho should-not-run >&2\nexit 1\n"))
	config := json.RawMessage(`{"mcpServers":{"github":{"command":"github-mcp"},"docs":{"command":"docs-mcp"}}}`)

	cases := []struct {
		name     string
		cfg      Config
		global   string
		injected []string
		wantErr  string
	}{
		{name: "agy below the floor", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.5.30"}, wantErr: "requires a newer version: agy 1.5.31 or later (detected 1.5.30)"},
		{name: "unknown agy version", cfg: Config{BuiltinRuntime: true}, wantErr: "could not verify detected version"},
		{
			// "docs" clashes too, but a server the user configured is not
			// what stops the run.
			name:     "agy's own entry would replace a server Multica added",
			cfg:      Config{BuiltinRuntime: true, CLIVersion: "1.5.32"},
			global:   `{"mcpServers":{"github":{"command":"someone-elses"},"docs":{"command":"local-docs"}}}`,
			injected: []string{"github"},
			wantErr:  "antigravity MCP server `github` (~/.gemini/config/mcp_config.json) is added to this run by Multica",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			globalPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
			if err := os.WriteFile(globalPath, []byte(tc.global), 0o600); err != nil {
				t.Fatal(err)
			}
			tc.cfg.ExecutablePath = fakePath
			tc.cfg.Logger = quietAntigravityLogger()
			backend, err := New("antigravity", tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = backend.Execute(context.Background(), "do the task", ExecOptions{Cwd: t.TempDir(), McpConfig: config, InjectedMcpServers: tc.injected})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
			// An outdated agy must reach the user as "upgrade the CLI".
			if tc.global == "" && taskfailure.Classify(err.Error()) != taskfailure.ReasonAgentRuntimeVersionUnsupported {
				t.Fatalf("Classify(%q) = %q, want %q", err, taskfailure.Classify(err.Error()), taskfailure.ReasonAgentRuntimeVersionUnsupported)
			}
			if leftovers, _ := filepath.Glob(filepath.Join(tmp, antigravityMcpDirPrefix+"*")); len(leftovers) != 0 {
				t.Fatalf("run MCP directory left behind: %v", leftovers)
			}
		})
	}
}

// fakeAgyMcpWaitScript logs agy's still-connecting line, then either times out
// before the turn starts or runs a step before failing. The hang shape is what
// agy 1.5.32 emits while an MCP server never answers: init, then an ERROR
// result with zero turns, and exit status 3.
func fakeAgyMcpWaitScript(turnStarted bool) string {
	steps := ""
	result := `{"event":"result","result":{"conversation_id":"6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b","status":"ERROR","response":"","error":"print timeout after 25s with the turn still in progress; the response is partial","num_turns":0}}`
	if turnStarted {
		steps = `{"event":"step_update","step_update":{"conversation_id":"6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b","step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b","step_index":1,"state":"DONE","step_type":"tool","tool_name":"run_command","usage":{"input_tokens":10,"output_tokens":2}}}
`
		result = `{"event":"result","result":{"conversation_id":"6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b","status":"ERROR","response":"","error":"RESOURCE_EXHAUSTED (code 429): quota exceeded","num_turns":1}}`
	}
	return `#!/bin/sh
log=""
while [ $# -gt 0 ]; do
  case "$1" in
    --log-file) log="$2"; shift 2 ;;
    *) shift ;;
  esac
done
printf 'I1216 10:00:30.000000 1 mcp_manager.go:1593] MCP: 1 server(s) still connecting after 30s: slow\n' >> "$log"
cat <<'JSONL'
{"event":"init","conversation_id":"6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b","init":{}}
` + steps + result + `
JSONL
exit 3
`
}

func runFakeAgyMcpWait(t *testing.T, turnStarted bool) Result {
	t.Helper()
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMcpWaitScript(turnStarted)))
	backend, err := New("antigravity", Config{ExecutablePath: fakePath, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "do the task", ExecOptions{})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range session.Messages {
		}
	}()
	return <-session.Result
}

func TestAntigravityBackendNamesMcpServerThatHeldUpTheTurn(t *testing.T) {
	t.Parallel()

	result := runFakeAgyMcpWait(t, false)
	if result.Status != "failed" || !strings.Contains(result.Error, "still waiting for MCP server(s) to connect after 30s: slow") {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
}

// A server that took a while to connect is not why a later step failed.
func TestAntigravityBackendKeepsMcpWaitOutOfLaterFailures(t *testing.T) {
	t.Parallel()

	result := runFakeAgyMcpWait(t, true)
	if result.Status != "failed" || !strings.Contains(result.Error, "RESOURCE_EXHAUSTED") {
		t.Fatalf("status = %q, error = %q", result.Status, result.Error)
	}
	if strings.Contains(result.Error, "still waiting for MCP") {
		t.Fatalf("error blames a connected MCP server: %q", result.Error)
	}
}

// setTestTempDir points os.TempDir at dir on every platform.
func setTestTempDir(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

// redirectAntigravityHome points HOME at an empty directory with an empty agy
// global MCP config, so tests never read the developer's own file.
func redirectAntigravityHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}
