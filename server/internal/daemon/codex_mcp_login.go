package daemon

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// codexMcpLogin points the user at the login the agent's Codex runs share when
// Codex reports an MCP server that needs one.
type codexMcpLogin struct {
	// Muted leaves the login command out of the transcript.
	Muted         bool
	TaskCodexHome string
	AuthHome      string
	// Executable is the codex the daemon launches. Empty falls back to `codex`
	// on PATH (custom runtime commands may not speak `mcp login`).
	Executable string
	Host       string
	GOOS       string
	Log        *slog.Logger
}

// notice is the run's ExecOptions.McpLoginNotice.
func (l codexMcpLogin) notice(server string) string {
	machine := "the runtime machine"
	if l.Host != "" {
		machine = fmt.Sprintf("the runtime machine (%s)", l.Host)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Codex MCP login needed: %s. Its tools are unavailable to this agent until someone logs in on %s. ", server, machine)

	unencrypted, err := execenv.PrepareCodexMcpLogin(l.TaskCodexHome, l.AuthHome, server, l.GOOS)
	switch {
	case errors.Is(err, execenv.ErrCodexMcpServerNotConfigured):
		// A Codex plugin's own server, or one with a static token: this login
		// would not help. The daemon log has the failure.
		return ""
	case errors.Is(err, execenv.ErrCodexMcpLoginNotShareable):
		b.WriteString("Codex's config.toml there sets `mcp_oauth_credentials_store = \"keyring\"`, which on that machine ties each login to a single Codex home, so runs cannot use it. Remove that setting or change it to \"auto\", then run the agent again.")
		return b.String()
	case err != nil:
		l.Log.Warn("codex mcp login unavailable", "server", server, "error", err)
		b.WriteString("Multica could not set up a login for the agent's runs to share; the daemon log on that machine has the reason.")
		return b.String()
	}
	// Checked after the shared login is prepared, so a login still works while
	// muted and a setup that needs fixing is still reported.
	if l.Muted {
		return ""
	}
	if unencrypted {
		fmt.Fprintf(&b, "The login is saved unencrypted in `%s` so that the agent's runs can share it: anyone who can read that folder can use it. Your own Codex and its logins stay as they are. ", l.AuthHome)
	}
	fmt.Fprintf(&b, "Run this there:\n\n    %s\n\nIf that machine has no browser, add `--no-browser`. The login is saved on that machine and the agent's next runs use it; the current run does not pick it up.", l.command(server))
	return b.String()
}

func (l codexMcpLogin) command(server string) string {
	exe := l.Executable
	if exe == "" {
		exe = "codex"
	}
	if l.GOOS == "windows" {
		// PowerShell has no per-command environment, and a CODEX_HOME left in
		// the session would redirect the user's own Codex. Assigning $null, the
		// value of an unset variable, unsets it again.
		return fmt.Sprintf("$codexHome = $env:CODEX_HOME; try { $env:CODEX_HOME = %s; & %s mcp login %s } finally { $env:CODEX_HOME = $codexHome }",
			powerShellLiteral(l.AuthHome), powerShellLiteral(exe), powerShellLiteral(server))
	}
	return fmt.Sprintf("CODEX_HOME=%s %s mcp login %s",
		posixShellLiteral(l.AuthHome), posixShellLiteral(exe), posixShellLiteral(server))
}
