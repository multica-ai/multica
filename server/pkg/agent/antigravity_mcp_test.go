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
	servers, dropped, err := antigravityMcpServers(raw)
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

func TestPartitionAntigravityShadowedMcp(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	global := filepath.Join(dir, "global.json")
	cwd := filepath.Join(dir, "work")
	workdirConfig := filepath.Join(cwd, ".agents", "mcp_config.json")
	if err := os.MkdirAll(filepath.Join(cwd, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	servers := map[string]any{
		"github":       map[string]any{"command": "github-mcp"},
		"docs":         map[string]any{"url": "https://docs.example.test/mcp"},
		"multica_apps": map[string]any{"url": "https://apps.example.test/mcp"},
	}

	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Missing, empty and malformed files shadow nothing.
	remaining, shadowed := partitionAntigravityShadowedMcp(servers, global, cwd)
	if len(shadowed) != 0 || !reflect.DeepEqual(remaining, servers) {
		t.Fatalf("missing files: remaining=%#v shadowed=%#v", remaining, shadowed)
	}
	write(global, "")
	write(workdirConfig, "{not json")
	remaining, shadowed = partitionAntigravityShadowedMcp(servers, global, cwd)
	if len(shadowed) != 0 || !reflect.DeepEqual(remaining, servers) {
		t.Fatalf("empty/malformed files: remaining=%#v shadowed=%#v", remaining, shadowed)
	}

	write(global, `{"mcpServers":{"other":{"command":"x"}}}`)
	remaining, shadowed = partitionAntigravityShadowedMcp(servers, global, cwd)
	if len(shadowed) != 0 || !reflect.DeepEqual(remaining, servers) {
		t.Fatalf("distinct names: remaining=%#v shadowed=%#v", remaining, shadowed)
	}

	// Global overlap omits shadowed server and preserves remaining entries.
	write(global, `{"mcpServers":{"github":{"command":"x"}}}`)
	write(workdirConfig, `{}`)
	remaining, shadowed = partitionAntigravityShadowedMcp(servers, global, cwd)
	wantRemaining := map[string]any{
		"docs":         servers["docs"],
		"multica_apps": servers["multica_apps"],
	}
	if !reflect.DeepEqual(remaining, wantRemaining) {
		t.Fatalf("global overlap remaining = %#v, want %#v", remaining, wantRemaining)
	}
	if len(shadowed) != 1 || shadowed[0].sourceLabel != "~/.gemini/config/mcp_config.json" ||
		shadowed[0].filePath != global || !slices.Equal(shadowed[0].servers, []string{"github"}) {
		t.Fatalf("global overlap shadowed = %#v", shadowed)
	}

	// Workdir overlap is reported with .agents/mcp_config.json label.
	write(global, `{}`)
	write(workdirConfig, `{"mcpServers":{"multica_apps":{"url":"https://other.test"}}}`)
	remaining, shadowed = partitionAntigravityShadowedMcp(servers, global, cwd)
	if len(remaining) != 2 || remaining["multica_apps"] != nil {
		t.Fatalf("workdir overlap remaining = %#v", remaining)
	}
	if len(shadowed) != 1 || shadowed[0].sourceLabel != ".agents/mcp_config.json" ||
		shadowed[0].filePath != workdirConfig || !slices.Equal(shadowed[0].servers, []string{"multica_apps"}) {
		t.Fatalf("workdir overlap shadowed = %#v", shadowed)
	}

	// Same server in both files is reported once under global; separate servers
	// overlapping across global and workdir keep sorted lists in source order.
	write(global, `{"mcpServers":{"github":{"command":"x"},"docs":{"url":"https://global.test"}}}`)
	write(workdirConfig, `{"mcpServers":{"github":{"command":"y"},"multica_apps":{"url":"https://work.test"}}}`)
	remaining, shadowed = partitionAntigravityShadowedMcp(servers, global, cwd)
	if len(remaining) != 0 {
		t.Fatalf("both files overlap remaining = %#v, want empty", remaining)
	}
	if len(shadowed) != 2 ||
		shadowed[0].sourceLabel != "~/.gemini/config/mcp_config.json" || !slices.Equal(shadowed[0].servers, []string{"docs", "github"}) ||
		shadowed[1].sourceLabel != ".agents/mcp_config.json" || !slices.Equal(shadowed[1].servers, []string{"multica_apps"}) {
		t.Fatalf("both files overlap shadowed = %#v", shadowed)
	}
}

func TestWriteAntigravityMcpDirIsPrivate(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}

	dir, err := writeAntigravityMcpDir(map[string]any{"probe": map[string]any{"command": "probe"}})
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
	args := buildAntigravityArgs("hello", "/tmp/agy.log", time.Minute, opts, false, quietAntigravityLogger())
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

// fakeAgyMcpRecorderScript records the prompt and copies the mcp_config.json
// of every --add-dir directory into out, so a test can see what agy would have
// loaded after the run directory is gone.
func fakeAgyMcpRecorderScript(out string) string {
	return `#!/bin/sh
out='` + out + `'
prev=""
for arg in "$@"; do
  if [ "$prev" = "-p" ]; then printf '%s' "$arg" > "$out/prompt"; fi
  if [ "$prev" = "--add-dir" ]; then
    printf '%s\n' "$arg" >> "$out/add-dirs"
    if [ -f "$arg/.agents/mcp_config.json" ]; then cp "$arg/.agents/mcp_config.json" "$out/mcp_config.json"; fi
  fi
  prev="$arg"
done
printf '%s\n' '{"event":"result","result":{"conversation_id":"5c2a1f8e-5b6f-4a51-9f0e-0f4f3b0d8a11","status":"SUCCESS","response":"ok"}}'
exit 0
`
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
	go func() {
		for range session.Messages {
		}
	}()
	select {
	case result := <-session.Result:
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

	prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
	if !strings.HasPrefix(string(prompt), "do the task") || !strings.Contains(string(prompt), "could not load these MCP servers in this run: `legacy`") {
		t.Fatalf("prompt = %q", prompt)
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
			prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
			if string(prompt) != "do the task" {
				t.Fatalf("prompt = %q", prompt)
			}
		})
	}
}

func TestAntigravityBackendRefusesManagedMcpItCannotLoad(t *testing.T) {
	redirectAntigravityHome(t)
	tmp := t.TempDir()
	setTestTempDir(t, tmp)
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\necho should-not-run >&2\nexit 1\n"))
	config := json.RawMessage(`{"mcpServers":{"github":{"command":"github-mcp"}}}`)

	cases := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{name: "agy below the floor", cfg: Config{BuiltinRuntime: true, CLIVersion: "1.5.30"}, wantErr: "requires a newer version: agy 1.5.31 or later (detected 1.5.30)"},
		{name: "unknown agy version", cfg: Config{BuiltinRuntime: true}, wantErr: "could not verify detected version"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.ExecutablePath = fakePath
			tc.cfg.Logger = quietAntigravityLogger()
			backend, err := New("antigravity", tc.cfg)
			if err != nil {
				t.Fatal(err)
			}
			_, err = backend.Execute(context.Background(), "do the task", ExecOptions{Cwd: t.TempDir(), McpConfig: config})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
			// An outdated agy must reach the user as "upgrade the CLI".
			if taskfailure.Classify(err.Error()) != taskfailure.ReasonAgentRuntimeVersionUnsupported {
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

func runFakeAntigravityMcpWithMessages(t *testing.T, cfg Config, opts ExecOptions) (Result, []Message, string) {
	t.Helper()
	out := t.TempDir()
	fakePath := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, fakePath, []byte(fakeAgyMcpRecorderScript(out)))
	cfg.ExecutablePath = fakePath
	if cfg.Logger == nil {
		cfg.Logger = quietAntigravityLogger()
	}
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
	var msgs []Message
	msgsDone := make(chan struct{})
	go func() {
		defer close(msgsDone)
		for msg := range session.Messages {
			msgs = append(msgs, msg)
		}
	}()
	select {
	case result := <-session.Result:
		<-msgsDone
		return result, msgs, out
	case <-ctx.Done():
		t.Fatal("timeout waiting for result")
		return Result{}, nil, ""
	}
}

func collectAntigravityNotices(msgs []Message) []string {
	var notices []string
	for _, msg := range msgs {
		if msg.Type == MessageNotice {
			notices = append(notices, msg.Content)
		}
	}
	return notices
}

func TestAntigravityBackendWarnsInsteadOfFailingOnMcpNameOverlap(t *testing.T) {
	t.Run("global overlap with different config continues with warning", func(t *testing.T) {
		home := redirectAntigravityHome(t)
		globalPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if err := os.WriteFile(globalPath, []byte(`{"mcpServers":{"github":{"command":"someone-elses"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var logs strings.Builder
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		cwd := t.TempDir()

		result, msgs, out := runFakeAntigravityMcpWithMessages(t,
			Config{BuiltinRuntime: true, CLIVersion: "1.5.30", Logger: logger},
			ExecOptions{Cwd: cwd, McpConfig: json.RawMessage(`{"mcpServers":{"github":{"command":"github-mcp"}}}`)},
		)
		if result.Status != "completed" || result.Error != "" {
			t.Fatalf("status=%q error=%q", result.Status, result.Error)
		}
		if !strings.Contains(logs.String(), "github") || !strings.Contains(logs.String(), globalPath) {
			t.Fatalf("warn log = %q, want github and %q", logs.String(), globalPath)
		}
		notices := collectAntigravityNotices(msgs)
		if len(notices) != 1 {
			t.Fatalf("notices = %#v, want 1 MessageNotice", notices)
		}
		if !strings.Contains(notices[0], "`github`") || !strings.Contains(notices[0], "~/.gemini/config/mcp_config.json") {
			t.Fatalf("notice = %q", notices[0])
		}
		if strings.Contains(notices[0], home) {
			t.Fatalf("notice leaked raw host path %q: %q", home, notices[0])
		}
		prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
		if !strings.Contains(string(prompt), "`github`") || !strings.Contains(string(prompt), "~/.gemini/config/mcp_config.json") {
			t.Fatalf("prompt = %q", prompt)
		}
		if _, err := os.Stat(filepath.Join(out, "mcp_config.json")); !os.IsNotExist(err) {
			t.Fatalf("expected no temp mcp_config.json when all active entries are shadowed")
		}
		addDirs, _ := os.ReadFile(filepath.Join(out, "add-dirs"))
		if dirs := strings.Fields(string(addDirs)); len(dirs) != 1 || dirs[0] != filepath.Clean(cwd) {
			t.Fatalf("--add-dir values = %v, want only [%s]", dirs, filepath.Clean(cwd))
		}
	})

	t.Run("mixed overlap omits shadowed servers and delivers remaining ones", func(t *testing.T) {
		home := redirectAntigravityHome(t)
		globalPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if err := os.WriteFile(globalPath, []byte(`{"mcpServers":{"github":{"command":"local-gh"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cwd := t.TempDir()
		workdirConfig := filepath.Join(cwd, ".agents", "mcp_config.json")
		if err := os.MkdirAll(filepath.Dir(workdirConfig), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(workdirConfig, []byte(`{"mcpServers":{"docs":{"url":"https://work.test/docs"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var logs strings.Builder
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))

		result, msgs, out := runFakeAntigravityMcpWithMessages(t,
			Config{BuiltinRuntime: true, CLIVersion: "1.6.0", Logger: logger},
			ExecOptions{Cwd: cwd, McpConfig: json.RawMessage(`{"mcpServers":{
				"github":{"command":"github-mcp"},
				"docs":{"url":"https://managed.test/docs"},
				"multica_apps":{"type":"http","url":"http://127.0.0.1:9/mcp","headers":{"Authorization":"Bearer t"}}
			}}`)},
		)
		if result.Status != "completed" || result.Error != "" {
			t.Fatalf("status=%q error=%q", result.Status, result.Error)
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
			t.Fatalf("delivered = %s, want %#v", delivered, want)
		}
		if !strings.Contains(logs.String(), "github") || !strings.Contains(logs.String(), "docs") {
			t.Fatalf("warn log = %q, want github and docs", logs.String())
		}
		notices := collectAntigravityNotices(msgs)
		if len(notices) != 1 ||
			!strings.Contains(notices[0], "`github`") || !strings.Contains(notices[0], "~/.gemini/config/mcp_config.json") ||
			!strings.Contains(notices[0], "`docs`") || !strings.Contains(notices[0], ".agents/mcp_config.json") {
			t.Fatalf("notices = %#v", notices)
		}
		prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
		if !strings.Contains(string(prompt), "`github`") || !strings.Contains(string(prompt), "`docs`") {
			t.Fatalf("prompt = %q", prompt)
		}
		addDirs, _ := os.ReadFile(filepath.Join(out, "add-dirs"))
		dirs := strings.Fields(string(addDirs))
		if len(dirs) != 2 || !strings.HasPrefix(filepath.Base(dirs[1]), antigravityMcpDirPrefix) {
			t.Fatalf("--add-dir values = %v", dirs)
		}
		if _, err := os.Stat(dirs[1]); !os.IsNotExist(err) {
			t.Fatalf("run MCP directory survived the run: %v", err)
		}
	})

	t.Run("overlap combined with dropped SSE server preserves both notices", func(t *testing.T) {
		home := redirectAntigravityHome(t)
		globalPath := filepath.Join(home, ".gemini", "config", "mcp_config.json")
		if err := os.WriteFile(globalPath, []byte(`{"mcpServers":{"github":{"command":"local-gh"}}}`), 0o600); err != nil {
			t.Fatal(err)
		}

		result, msgs, out := runFakeAntigravityMcpWithMessages(t,
			Config{BuiltinRuntime: true, CLIVersion: "1.6.0"},
			ExecOptions{Cwd: t.TempDir(), McpConfig: json.RawMessage(`{"mcpServers":{
				"github":{"command":"github-mcp"},
				"legacy":{"type":"sse","url":"https://example.test/sse"}
			}}`)},
		)
		if result.Status != "completed" || result.Error != "" {
			t.Fatalf("status=%q error=%q", result.Status, result.Error)
		}
		notices := collectAntigravityNotices(msgs)
		if len(notices) != 1 || !strings.Contains(notices[0], "`github`") {
			t.Fatalf("notices = %#v", notices)
		}
		prompt, _ := os.ReadFile(filepath.Join(out, "prompt"))
		if !strings.Contains(string(prompt), "could not load these MCP servers in this run: `legacy`") ||
			!strings.Contains(string(prompt), "`github`") {
			t.Fatalf("prompt = %q", prompt)
		}
	})

	t.Run("no overlap emits no transcript notice", func(t *testing.T) {
		redirectAntigravityHome(t)
		result, msgs, _ := runFakeAntigravityMcpWithMessages(t,
			Config{BuiltinRuntime: true, CLIVersion: "1.6.0"},
			ExecOptions{Cwd: t.TempDir(), McpConfig: json.RawMessage(`{"mcpServers":{
				"multica_apps":{"type":"http","url":"http://127.0.0.1:9/mcp"}
			}}`)},
		)
		if result.Status != "completed" || result.Error != "" {
			t.Fatalf("status=%q error=%q", result.Status, result.Error)
		}
		if notices := collectAntigravityNotices(msgs); len(notices) != 0 {
			t.Fatalf("unexpected notices: %#v", notices)
		}
	})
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
