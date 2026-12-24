package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeCodexLoginTask(t *testing.T, config string) codexMcpLogin {
	t.Helper()
	root := t.TempDir()
	l := codexMcpLogin{
		TaskCodexHome: filepath.Join(root, "task", "codex-home"),
		AuthHome:      filepath.Join(root, "it's here"),
		Executable:    "/usr/local/bin/codex",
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
	got := l.action("canva")
	if got.Server != "canva" || got.Warning != "" || got.Command != "CODEX_HOME='"+strings.ReplaceAll(l.AuthHome, "'", `'\''`)+"' /usr/local/bin/codex mcp login canva" {
		t.Fatalf("login action = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(l.AuthHome, "config.toml")); err != nil {
		t.Fatal(err)
	}
	if got := l.action("some-plugin-server"); got.Server != "" {
		t.Fatalf("unexpected action for plugin: %+v", got)
	}
	l.AuthHome = ""
	if got := l.action("canva"); got.Warning != "unavailable" || got.Command != "" {
		t.Fatalf("missing home should not offer a command: %+v", got)
	}
	encrypted := writeCodexLoginTask(t, canva)
	encrypted.GOOS = "windows"
	shareCodexCredentials(t, encrypted)
	if got := encrypted.action("canva"); got.Warning != "unencrypted" || got.Command != encrypted.command("canva") {
		t.Fatalf("expected plain file warning: %+v", got)
	}
	keyring := writeCodexLoginTask(t, "mcp_oauth_credentials_store = \"keyring\"\n"+canva)
	keyring.GOOS = "windows"
	if got := keyring.action("canva"); got.Warning != "keyring" || got.Command != "" {
		t.Fatalf("a login that runs cannot use should not be offered: %+v", got)
	}
}

func TestMcpLoginStatusPerAgentAndServer(t *testing.T) {
	t.Parallel()
	login := writeCodexLoginTask(t, "[mcp_servers.a]\nurl='https://example.org/a'\n[mcp_servers.b]\nurl='https://example.org/b'\n")
	var s mcpLoginStatus
	run := time.Now()
	first, second := mcpLoginScope{"rt", "one"}, mcpLoginScope{"rt", "two"}
	for _, server := range []string{"a", "b", "a"} {
		s.codex(first, run, login, server, true)
	}
	s.codex(second, run, login, "a", true)
	s.codex(mcpLoginScope{"other", "one"}, run, login, "a", true)
	if got := s.snapshot("rt"); len(got) != 3 || got[0].Server != "a" || got[1].AgentID != "two" || got[2].Server != "b" {
		t.Fatalf("snapshot = %+v", got)
	}
	s.codex(first, run.Add(time.Second), login, "a", false)
	s.codex(first, run, login, "a", true)
	if got := s.snapshot("rt"); len(got) != 2 || got[0].AgentID != "two" || got[1].Server != "b" {
		t.Fatalf("after login = %+v", got)
	}
	s.codex(first, run.Add(time.Second), login, "b", false)
	s.codex(second, run, login, "a", false)
	if got := s.snapshot("rt"); len(got) != 0 {
		t.Fatalf("stale actions: %+v", got)
	}
}

func TestMcpLoginStatusReconcilesCodexConfig(t *testing.T) {
	t.Parallel()
	login := writeCodexLoginTask(t, `
[mcp_servers.removed]
url = "https://example.org/removed"
[mcp_servers.kept]
url = "https://example.org/kept"
[mcp_servers.disabled]
url = "https://example.org/disabled"
`)
	var s mcpLoginStatus
	scope, start := mcpLoginScope{"rt", "agent"}, time.Now()
	for _, server := range []string{"removed", "kept", "disabled"} {
		s.codex(scope, start, login, server, true)
	}
	s.beginCodex(scope, start.Add(time.Second), t.TempDir())
	if got := s.snapshot("rt"); len(got) != 3 {
		t.Fatalf("unreadable config lost sign-ins: %+v", got)
	}
	next := writeCodexLoginTask(t, `
[mcp_servers.kept]
url = "https://example.org/kept"
[mcp_servers.disabled]
url = "https://example.org/disabled"
enabled = false
`)
	s.beginCodex(scope, start.Add(2*time.Second), next.TaskCodexHome)
	s.codex(scope, start, login, "removed", true)
	if got := s.snapshot("rt"); len(got) != 1 || got[0].Server != "kept" {
		t.Fatalf("unexpected sign-ins after config change: %+v", got)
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

func TestRuntimeMcpLoginReport(t *testing.T) {
	got := make(chan map[string]any, 1)
	d, _ := localSkillReportDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		got <- body
	})
	d.runtimeIndex = map[string]Runtime{"rt": {ID: "rt", Provider: "codex"}}
	login := writeCodexLoginTask(t, "[mcp_servers.design]\nurl='https://example.org/private'\n")
	for _, needed := range []bool{true, false} {
		d.mcpLogins.codex(mcpLoginScope{"rt", "agent"}, time.Now(), login, "design", needed)
		d.handleHeartbeatActions(t.Context(), "rt", &HeartbeatResponse{PendingLocalSkills: &PendingLocalSkills{ID: "query", McpLoginsOnly: true}})
		select {
		case result := <-got:
			actions, ok := result["mcp_logins"].([]any)
			if !ok || (len(actions) == 1) != needed || result["status"] != "completed" || len(result) != 2 || strings.Contains(fmt.Sprint(result), "example.org") {
				t.Fatalf("unexpected login report: %+v", result)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no login report")
		}
	}
}
