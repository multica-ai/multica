package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeCodexLoginTask(t *testing.T, config string) codexMcpLogin {
	t.Helper()
	root := t.TempDir()
	l := codexMcpLogin{
		TaskCodexHome: filepath.Join(root, "task", "codex-home"),
		AuthHome:      filepath.Join(root, "it's here"),
		Executable:    "/usr/local/bin/codex",
		Host:          "studio",
		GOOS:          "darwin",
		Log:           quietTaskLog(),
	}
	for _, dir := range []string{l.TaskCodexHome, l.AuthHome} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(l.TaskCodexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return l
}

func TestCodexMcpLoginNotice(t *testing.T) {
	t.Parallel()

	const canva = "[mcp_servers.canva]\nurl = \"https://mcp.canva.com/mcp\"\n"
	l := writeCodexLoginTask(t, canva)
	got := l.notice("canva")
	for _, want := range []string{
		"Codex MCP login needed: canva.",
		"the runtime machine (studio)",
		"    CODEX_HOME='" + strings.ReplaceAll(l.AuthHome, "'", `'\''`) + "' /usr/local/bin/codex mcp login canva\n",
		"next runs use it",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("notice missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "unencrypted") {
		t.Fatalf("a keychain login is not saved unencrypted:\n%s", got)
	}
	if strings.Contains(got, l.TaskCodexHome) {
		t.Fatalf("notice points at the task's own home:\n%s", got)
	}
	// The command works from the login home alone.
	if _, err := os.Stat(filepath.Join(l.AuthHome, "config.toml")); err != nil {
		t.Fatalf("login home has no config: %v", err)
	}

	if got := l.notice("some-plugin-server"); got != "" {
		t.Fatalf("a server the agent was not assigned should post nothing: %s", got)
	}

	l.AuthHome = ""
	if got := l.notice("canva"); !strings.Contains(got, "login needed: canva") || strings.Contains(got, "mcp login canva") {
		t.Fatalf("without a login home the notice should name the server and give no command:\n%s", got)
	}

	// Where Codex encrypts logins per home, a shared one is a plain file: the
	// user learns that before the command, and has no setting to change.
	encrypted := writeCodexLoginTask(t, canva)
	encrypted.GOOS = "windows"
	shareCodexCredentials(t, encrypted)
	got = encrypted.notice("canva")
	warning := strings.Index(got, "unencrypted in `"+encrypted.AuthHome+"`")
	command := strings.Index(got, encrypted.command("canva"))
	if warning < 0 || command < warning || strings.Contains(got, "mcp_oauth_credentials_store") {
		t.Fatalf("notice should warn about the plain file and then give the command:\n%s", got)
	}

	// Only an explicit keyring setting has to change, and not to plain text.
	keyring := writeCodexLoginTask(t, "mcp_oauth_credentials_store = \"keyring\"\n"+canva)
	keyring.GOOS = "windows"
	got = keyring.notice("canva")
	if !strings.Contains(got, `change it to "auto"`) || strings.Contains(got, "mcp login canva") {
		t.Fatalf("a login that runs cannot use should not be offered:\n%s", got)
	}
}

func shareCodexCredentials(t *testing.T, l codexMcpLogin) {
	t.Helper()
	store := filepath.Join(l.AuthHome, ".credentials.json")
	if err := os.WriteFile(store, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(store, filepath.Join(l.TaskCodexHome, ".credentials.json")); err != nil {
		t.Fatal(err)
	}
}

func TestCodexMcpLoginWindowsCommandRestoresCodexHome(t *testing.T) {
	t.Parallel()

	got := codexMcpLogin{AuthHome: `C:\Users\o'neil\auth`, GOOS: "windows"}.command("canva")
	want := `$codexHome = $env:CODEX_HOME; try { $env:CODEX_HOME = 'C:\Users\o''neil\auth'; & 'codex' mcp login 'canva' } finally { $env:CODEX_HOME = $codexHome }`
	if got != want {
		t.Fatalf("command = %s\nwant      %s", got, want)
	}
}

func TestMutedCodexMcpLoginNotice(t *testing.T) {
	login := writeCodexLoginTask(t, "[mcp_servers.canva]\nurl = \"https://mcp.canva.com/mcp\"\n")
	login.Muted = true
	if got := login.notice("canva"); got != "" {
		t.Fatalf("notice = %q, want none", got)
	}
	// The login is still prepared, so running the command later works.
	data, err := os.ReadFile(filepath.Join(login.AuthHome, "config.toml"))
	if err != nil || !strings.Contains(string(data), "https://mcp.canva.com/mcp") {
		t.Fatalf("shared login config = %q, err = %v", data, err)
	}

	login.AuthHome = ""
	if got := login.notice("canva"); !strings.Contains(got, "could not set up a login") {
		t.Fatalf("notice = %q, want the setup error", got)
	}
}

func TestMutedMcpLoginNoticesPrompt(t *testing.T) {
	task := Task{ChatSessionID: "chat", ChatMessage: "hello"}
	const want = "MCP login notices are muted in this chat."
	if out := BuildPrompt(task, "codex"); strings.Contains(out, want) {
		t.Fatalf("default prompt mentions muted notices:\n%s", out)
	}
	if out := BuildPrompt(task, "codex", WithMutedMcpLoginNotices()); !strings.Contains(out, want) {
		t.Fatalf("muted prompt does not tell the agent:\n%s", out)
	}
}
