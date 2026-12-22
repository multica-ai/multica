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

	keyring := writeCodexLoginTask(t, "mcp_oauth_credentials_store = \"keyring\"\n"+canva)
	keyring.GOOS = "windows"
	if got := keyring.notice("canva"); !strings.Contains(got, `mcp_oauth_credentials_store = "keyring"`) || strings.Contains(got, "mcp login canva") {
		t.Fatalf("a login that runs cannot use should not be offered:\n%s", got)
	}
}

func TestCodexMcpLoginWindowsCommandRestoresCodexHome(t *testing.T) {
	t.Parallel()

	got := codexMcpLogin{AuthHome: `C:\Users\o'neil\auth`, GOOS: "windows"}.command("canva")
	want := `$env:CODEX_HOME = 'C:\Users\o''neil\auth'; & 'codex' mcp login 'canva'; Remove-Item Env:CODEX_HOME`
	if got != want {
		t.Fatalf("command = %s\nwant      %s", got, want)
	}
}
