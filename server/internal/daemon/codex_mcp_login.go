package daemon

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// codexMcpLogin points the user at the login the agent's Codex runs share when
// Codex reports an MCP server that needs one.
type codexMcpLogin struct {
	TaskCodexHome string
	AuthHome      string
	// Executable is the codex the daemon launches. Empty falls back to `codex`
	// on PATH (custom runtime commands may not speak `mcp login`).
	Executable string
	GOOS       string
	Log        *slog.Logger
}

func (l codexMcpLogin) action(server string) protocol.RuntimeMcpLogin {
	action := protocol.RuntimeMcpLogin{Server: server}
	unencrypted, err := execenv.PrepareCodexMcpLogin(l.TaskCodexHome, l.AuthHome, server, l.GOOS)
	switch {
	case errors.Is(err, execenv.ErrCodexMcpServerNotConfigured):
		// A plugin or static token. A local OAuth login cannot fix it.
		return protocol.RuntimeMcpLogin{}
	case errors.Is(err, execenv.ErrCodexMcpLoginNotShareable):
		action.Warning = "keyring"
	case err != nil:
		l.Log.Warn("codex mcp login unavailable", "server", server, "error", err)
		action.Warning = "unavailable"
	default:
		if unencrypted {
			action.Warning = "unencrypted"
		}
		action.Command = l.command(server)
	}
	return action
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
