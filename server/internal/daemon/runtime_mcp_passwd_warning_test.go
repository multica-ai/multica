package daemon

import (
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeMcpPasswdHomeMismatchWarns(t *testing.T) {
	home, passwd := t.TempDir(), t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	oldUser, oldLog := runtimeMcpUser, slog.Default()
	t.Cleanup(func() { runtimeMcpUser = oldUser; slog.SetDefault(oldLog) })
	runtimeMcpUser = func() (*user.User, error) { return &user.User{HomeDir: passwd}, nil }
	var logs strings.Builder
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	check := func(want bool) {
		t.Helper()
		if got := strings.Contains(logs.String(), "passwd_config="); got != want || strings.Contains(logs.String(), "secret") {
			t.Errorf("want warning=%v, got %q", want, logs.String())
		}
		logs.Reset()
	}
	inventory := func(provider string, count int, want bool) {
		t.Helper()
		servers, supported, err := listRuntimeLocalMcpServers(provider, "")
		if err != nil || !supported || len(servers) != count {
			t.Fatalf("inventory: %v, %v, %v", servers, supported, err)
		}
		check(want)
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inventory("claude", 0, false)
	write(filepath.Join(passwd, ".claude.json"), "invalid-json-secret")
	inventory("claude", 0, true)
	for _, override := range []string{"", t.TempDir()} {
		merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", []byte("{}"), map[string]string{"CLAUDE_CONFIG_DIR": override})
		if err != nil || string(merged) != `{"mcpServers":{}}` {
			t.Fatalf("task merge: %s, %v", merged, err)
		}
		check(override == "")
	}
	// Claude Code creates this file by itself, without any servers.
	write(filepath.Join(home, ".claude.json"), `{"numStartups":1}`)
	inventory("claude", 0, true)
	if _, err := mergeRuntimeAndAgentMcpConfig("claude", "", []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	check(true)
	write(filepath.Join(home, ".claude.json"), `{"mcpServers":{"docs":{"command":"docs-mcp"}}}`)
	inventory("claude", 1, false)
	write(filepath.Join(passwd, ".config", "opencode", "opencode.jsonc"), "invalid-json-secret")
	inventory("opencode", 0, true)
	write(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), "{}")
	inventory("opencode", 0, true)
	write(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), `{"mcp":{"docs":{"type":"local","command":["docs-mcp"]}}}`)
	inventory("opencode", 1, false)

	t.Run("same files under both homes", func(t *testing.T) {
		passwd = filepath.Join(t.TempDir(), "home")
		if err := os.Symlink(home, passwd); err != nil {
			t.Skipf("symlink: %v", err)
		}
		write(filepath.Join(home, ".claude.json"), `{"numStartups":1}`)
		inventory("claude", 0, false)
		write(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), "{}")
		inventory("opencode", 0, false)
	})
}
