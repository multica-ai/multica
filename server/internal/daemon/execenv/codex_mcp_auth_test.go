package execenv

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const canvaServerTOML = "[mcp_servers.canva]\nurl = \"https://mcp.canva.com/mcp\"\n"

// codexRewriteCredentials saves the credentials file the way Codex does:
// O_NOFOLLOW is emulated by refusing links, then truncate and write in place.
func codexRewriteCredentials(t *testing.T, home, content string) {
	t.Helper()
	path := filepath.Join(home, codexMcpCredentialsFile)
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		t.Fatalf("%s must be a regular file for Codex to write it, got %v", path, info.Mode())
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func readCredentials(t *testing.T, home string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(home, codexMcpCredentialsFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func prepareTestCodexHome(t *testing.T, root, task, authHome, goos string) string {
	t.Helper()
	home := filepath.Join(root, "ws", task, codexHomeDirName)
	if err := prepareCodexHomeWithOpts(home, CodexHomeOptions{GOOS: goos, McpAuthHome: authHome}, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("prepare %s: %v", task, err)
	}
	return home
}

func TestCodexMcpLoginIsSharedByAnAgentsTasks(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	root := t.TempDir()
	authHome := CodexMcpAuthHome(root, "agent-1")

	first := prepareTestCodexHome(t, root, "task-1", authHome, "linux")
	if got := readCredentials(t, first); got != "{}" {
		t.Fatalf("a new agent should start with an empty login file, got %q", got)
	}

	// A login from the login home reaches a task that already exists, a later
	// task, and survives the first task's cleanup.
	codexRewriteCredentials(t, authHome, `{"canva|1":{"access_token":"a"}}`)
	if got := readCredentials(t, first); !strings.Contains(got, `"a"`) {
		t.Fatalf("existing task does not see the login: %s", got)
	}
	second := prepareTestCodexHome(t, root, "task-2", authHome, "linux")
	codexRewriteCredentials(t, second, `{"canva|1":{"access_token":"refreshed"}}`)
	if err := os.RemoveAll(filepath.Dir(first)); err != nil {
		t.Fatal(err)
	}
	third := prepareTestCodexHome(t, root, "task-3", authHome, "linux")
	if got := readCredentials(t, third); !strings.Contains(got, "refreshed") {
		t.Fatalf("a token one task refreshed did not reach the next: %s", got)
	}

	// Another agent has its own logins.
	other := prepareTestCodexHome(t, root, "task-4", CodexMcpAuthHome(root, "agent-2"), "linux")
	if got := readCredentials(t, other); got != "{}" {
		t.Fatalf("another agent sees the login: %s", got)
	}

	// Codex deletes the file with its last login. A reused task must not bring
	// the old login back.
	if err := os.Remove(filepath.Join(authHome, codexMcpCredentialsFile)); err != nil {
		t.Fatal(err)
	}
	prepareTestCodexHome(t, root, "task-2", authHome, "linux")
	if got := readCredentials(t, second); got != "{}" {
		t.Fatalf("logout did not reach a reused task: %s", got)
	}
}

func TestCodexMcpRefreshLocksAreShared(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	root := t.TempDir()
	authHome := CodexMcpAuthHome(root, "agent-1")

	// A home prepared by an older daemon has a lock directory of its own.
	reused := filepath.Join(root, "ws", "task-1", codexHomeDirName)
	if err := os.MkdirAll(filepath.Join(reused, codexMcpOAuthLocksDir), 0o755); err != nil {
		t.Fatal(err)
	}
	homes := []string{
		prepareTestCodexHome(t, root, "task-1", authHome, "linux"),
		// Without an agent the keyring login is still shared, so the locks are.
		prepareTestCodexHome(t, root, "task-2", "", "linux"),
		authHome,
	}
	want, err := os.Stat(filepath.Join(shared, codexMcpOAuthLocksDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, home := range homes {
		got, err := os.Stat(filepath.Join(home, codexMcpOAuthLocksDir))
		if err != nil || !os.SameFile(got, want) {
			t.Fatalf("%s does not use the shared lock directory: %v", home, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(homes[1], codexMcpCredentialsFile)); !os.IsNotExist(err) {
		t.Fatalf("a task without an agent should keep its logins local: %v", err)
	}
}

func TestCodexMcpFileStoreReplacesOnlyThePerHomeStore(t *testing.T) {
	cases := []struct {
		name, goos, config, want string
	}{
		{"windows default", "windows", canvaServerTOML, "file"},
		{"windows explicit auto", "windows", "model = \"m\"\nmcp_oauth_credentials_store = \"auto\"\n" + canvaServerTOML, "file"},
		{"windows without a config", "windows", "", "file"},
		{"windows keyring is the user's choice", "windows", "mcp_oauth_credentials_store = \"keyring\"\n", "keyring"},
		{"windows with encrypted storage off", "windows", "[features]\nsecret_auth_storage = false\n", ""},
		{"macos default", "darwin", canvaServerTOML, ""},
		{"linux default", "linux", canvaServerTOML, ""},
		{"macos with encrypted storage on", "darwin", "[features]\nsecret_auth_storage = true\n", "file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shared := t.TempDir()
			t.Setenv("CODEX_HOME", shared)
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(shared, "config.toml"), []byte(tc.config), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			// Twice: the second run reuses the home.
			prepareTestCodexHome(t, root, "task", CodexMcpAuthHome(root, "a"), tc.goos)
			home := prepareTestCodexHome(t, root, "task", CodexMcpAuthHome(root, "a"), tc.goos)

			data, err := os.ReadFile(filepath.Join(home, "config.toml"))
			if err != nil {
				t.Fatal(err)
			}
			var got codexMcpOAuthConfig
			if err := toml.Unmarshal(data, &got); err != nil {
				t.Fatalf("invalid config: %v\n%s", err, data)
			}
			if got.Store != tc.want {
				t.Fatalf("store = %q, want %q\n%s", got.Store, tc.want, data)
			}
			if source, _ := os.ReadFile(filepath.Join(shared, "config.toml")); string(source) != tc.config {
				t.Fatalf("the user's own config changed:\n%s", source)
			}
		})
	}
}

func TestPrepareCodexMcpLogin(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	root := t.TempDir()
	authHome := CodexMcpAuthHome(root, "agent-1")
	home := prepareTestCodexHome(t, root, "task-1", authHome, "windows")
	config := filepath.Join(home, "config.toml")
	appendTaskConfig := func(s string) {
		t.Helper()
		data, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, append(data, s...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	appendTaskConfig("\n" + canvaServerTOML + `
[mcp_servers.multica_apps]
url = "http://127.0.0.1:1/s/slot-secret/apps/multica_apps"

[mcp_servers.header]
url = "https://header.example/mcp"
http_headers = { authorization = "Bearer task-secret" }

[mcp_servers.figma]
url = "https://mcp.figma.com/mcp"

[mcp_servers.token]
url = "https://token.example/mcp"
bearer_token_env_var = "TOKEN"

[mcp_servers.local]
command = "npx"
env = { KEY = "stdio-secret" }
`)

	for _, name := range []string{"canva", "figma"} {
		if err := PrepareCodexMcpLogin(home, authHome, name, "windows"); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(authHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var login struct {
		Store   string                    `toml:"mcp_oauth_credentials_store"`
		Servers map[string]map[string]any `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(data, &login); err != nil {
		t.Fatal(err)
	}
	if login.Store != "file" || len(login.Servers) != 2 ||
		login.Servers["canva"]["url"] != "https://mcp.canva.com/mcp" ||
		login.Servers["figma"]["url"] != "https://mcp.figma.com/mcp" {
		t.Fatalf("login config should hold the two servers that asked for a login, in the task's store:\n%s", data)
	}
	if strings.Contains(string(data), "secret") {
		t.Fatalf("login config keeps a credential:\n%s", data)
	}

	for _, name := range []string{"plugin-server", "header", "token", "local"} {
		if err := PrepareCodexMcpLogin(home, authHome, name, "windows"); !errors.Is(err, ErrCodexMcpServerNotConfigured) {
			t.Fatalf("%s: err = %v, want ErrCodexMcpServerNotConfigured", name, err)
		}
	}

	// A file store the task does not share would swallow the login.
	if err := os.Remove(filepath.Join(home, codexMcpCredentialsFile)); err != nil {
		t.Fatal(err)
	}
	if err := PrepareCodexMcpLogin(home, authHome, "canva", "windows"); err == nil {
		t.Fatal("want an error when the task does not share the agent's credentials")
	}

	if err := os.WriteFile(config, []byte("mcp_oauth_credentials_store = \"keyring\"\n"+canvaServerTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := PrepareCodexMcpLogin(home, authHome, "canva", "windows"); !errors.Is(err, ErrCodexMcpLoginNotShareable) {
		t.Fatalf("windows keyring: err = %v, want ErrCodexMcpLoginNotShareable", err)
	}
	if err := PrepareCodexMcpLogin(home, authHome, "canva", "darwin"); err != nil {
		t.Fatalf("the macOS keychain is shared across homes: %v", err)
	}
}
