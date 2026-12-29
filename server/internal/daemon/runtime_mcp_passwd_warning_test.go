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
	inventory := func(provider string, want bool) {
		t.Helper()
		servers, supported, err := listRuntimeLocalMcpServers(provider, "")
		if err != nil || !supported || len(servers) != 0 {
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
	inventory("claude", false)
	write(filepath.Join(passwd, ".claude.json"), "invalid-json-secret")
	inventory("claude", true)
	for _, override := range []string{"", t.TempDir()} {
		merged, err := mergeRuntimeAndAgentMcpConfig("claude", "", []byte("{}"), map[string]string{"CLAUDE_CONFIG_DIR": override})
		if err != nil || string(merged) != `{"mcpServers":{}}` {
			t.Fatalf("task merge: %s, %v", merged, err)
		}
		check(override == "")
	}
	write(filepath.Join(home, ".claude.json"), "{}")
	inventory("claude", false)
	write(filepath.Join(passwd, ".config", "opencode", "opencode.jsonc"), "invalid-json-secret")
	inventory("opencode", true)
	write(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), "{}")
	inventory("opencode", false)
}
