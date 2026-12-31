package execenv

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const canvaServerTOML = "[mcp_servers.canva]\nurl = \"https://mcp.canva.com/mcp\"\n"

// codexSetCredential saves one login the way Codex does, or removes it when
// token is empty: it refuses links, rewrites the file in place, and deletes the
// file instead when no entry is left.
func codexSetCredential(t *testing.T, home, key, token string) {
	t.Helper()
	path := filepath.Join(home, codexMcpCredentialsFile)
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s must be a regular file for Codex to write it, got %v", path, info.Mode())
	}
	var entries map[string]map[string]any
	if err := json.Unmarshal([]byte(readCredentials(t, home)), &entries); err != nil {
		t.Fatal(err)
	}
	if token == "" {
		delete(entries, key)
	} else {
		entries[key] = map[string]any{"access_token": token}
	}
	if len(entries) == 0 {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	// O_TRUNC on the existing file: in place, like Codex.
	if err := os.WriteFile(path, data, 0o600); err != nil {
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
	if got := readCredentials(t, first); got != codexMcpCredentialsSeed {
		t.Fatalf("a new agent should start without logins, got %q", got)
	}

	// A login from the login home reaches a task that already exists, a later
	// task, and survives the first task's cleanup.
	codexSetCredential(t, authHome, "canva|1", "a")
	if got := readCredentials(t, first); !strings.Contains(got, `"a"`) {
		t.Fatalf("existing task does not see the login: %s", got)
	}
	second := prepareTestCodexHome(t, root, "task-2", authHome, "linux")
	codexSetCredential(t, second, "canva|1", "refreshed")
	if err := os.RemoveAll(filepath.Dir(first)); err != nil {
		t.Fatal(err)
	}
	third := prepareTestCodexHome(t, root, "task-3", authHome, "linux")
	if got := readCredentials(t, third); !strings.Contains(got, "refreshed") {
		t.Fatalf("a token one task refreshed did not reach the next: %s", got)
	}

	// Another agent has its own logins.
	other := prepareTestCodexHome(t, root, "task-4", CodexMcpAuthHome(root, "agent-2"), "linux")
	if got := readCredentials(t, other); got != codexMcpCredentialsSeed {
		t.Fatalf("another agent sees the login: %s", got)
	}

	// Logging out of the last server clears the tokens in every task, including
	// those nothing prepares again.
	codexSetCredential(t, authHome, "canva|1", "")
	for _, home := range []string{authHome, second, third} {
		if got := readCredentials(t, home); strings.Contains(got, "canva") || strings.Contains(got, "refreshed") {
			t.Fatalf("%s still holds the logged-out login: %s", home, got)
		}
	}
	codexSetCredential(t, authHome, "canva|1", "again")
	if got := readCredentials(t, second); !strings.Contains(got, "again") {
		t.Fatalf("a new login does not reach an existing task: %s", got)
	}
}

// The first tasks of an agent can start together and all create its login home.
func TestCodexMcpAuthConcurrentFirstTasks(t *testing.T) {
	shared := t.TempDir()
	t.Setenv("CODEX_HOME", shared)
	locks := filepath.Join(shared, codexMcpOAuthLocksDir)
	root := t.TempDir()
	for round := range 50 {
		authHome := CodexMcpAuthHome(root, fmt.Sprintf("agent-%d", round))
		errs := make([]error, 4)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range errs {
			home := filepath.Join(root, fmt.Sprintf("task-%d-%d", round, i))
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			wg.Go(func() {
				<-start
				errs[i] = linkCodexMcpCredentials(home, authHome, locks)
				if errs[i] == nil && !codexMcpCredentialsLinked(home, authHome) {
					errs[i] = errors.New("credentials not linked")
				}
			})
		}
		close(start)
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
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

// The user's own store setting is never changed. Where Codex encrypts logins per
// home, only the login home uses the file, which "auto" runs fall back to.
func TestCodexMcpLoginStore(t *testing.T) {
	cases := []struct {
		name, goos, config string
		wantStore          string
		wantErr            error
	}{
		{"windows default", "windows", "", "file", nil},
		{"windows auto", "windows", "mcp_oauth_credentials_store = \"auto\"\n", "file", nil},
		{"windows quoted auto", "windows", "\"mcp_oauth_credentials_store\" = \"auto\"\n", "file", nil},
		{"windows keyring", "windows", "mcp_oauth_credentials_store = \"keyring\"\n", "", ErrCodexMcpLoginNotShareable},
		{"windows file", "windows", "mcp_oauth_credentials_store = \"file\"\n", "file", nil},
		{"windows with encrypted storage off", "windows", "features.secret_auth_storage = false\n", "", nil},
		{"macos default", "darwin", "", "", nil},
		{"macos keyring", "darwin", "mcp_oauth_credentials_store = \"keyring\"\n", "keyring", nil},
		{"linux default", "linux", "", "", nil},
		{"macos with encrypted storage on", "darwin", "features.secret_auth_storage = true\n", "file", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shared := t.TempDir()
			t.Setenv("CODEX_HOME", shared)
			userConfig := filepath.Join(shared, "config.toml")
			if err := os.WriteFile(userConfig, []byte(tc.config+canvaServerTOML), 0o600); err != nil {
				t.Fatal(err)
			}
			store := func(path string) string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var cfg codexMcpOAuthConfig
				if err := toml.Unmarshal(data, &cfg); err != nil {
					t.Fatalf("invalid config: %v\n%s", err, data)
				}
				return cfg.Store
			}
			root := t.TempDir()
			authHome := CodexMcpAuthHome(root, "a")
			home := prepareTestCodexHome(t, root, "task", authHome, tc.goos)
			if got, want := store(filepath.Join(home, "config.toml")), store(userConfig); got != want {
				t.Fatalf("task store = %q, want the user's %q", got, want)
			}
			if !codexMcpCredentialsLinked(home, authHome) {
				t.Fatal("the task does not share the agent's credentials file")
			}

			unencrypted, err := PrepareCodexMcpLogin(home, authHome, "canva", tc.goos)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if data, _ := os.ReadFile(userConfig); string(data) != tc.config+canvaServerTOML {
				t.Fatalf("the user's own config changed:\n%s", data)
			}
			if err != nil {
				return
			}
			if unencrypted != (tc.wantStore == "file") {
				t.Fatalf("unencrypted = %t with store %q", unencrypted, tc.wantStore)
			}
			if got := store(filepath.Join(authHome, "config.toml")); got != tc.wantStore {
				t.Fatalf("login store = %q, want %q", got, tc.wantStore)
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
		if _, err := PrepareCodexMcpLogin(home, authHome, name, "windows"); err != nil {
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
		if _, err := PrepareCodexMcpLogin(home, authHome, name, "windows"); !errors.Is(err, ErrCodexMcpServerNotConfigured) {
			t.Fatalf("%s: err = %v, want ErrCodexMcpServerNotConfigured", name, err)
		}
	}

	// A file store the task does not share would swallow the login.
	if err := os.Remove(filepath.Join(home, codexMcpCredentialsFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareCodexMcpLogin(home, authHome, "canva", "windows"); err == nil {
		t.Fatal("want an error when the task does not share the agent's credentials")
	}
}
