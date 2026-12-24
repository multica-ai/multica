package daemon

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// cursorMcpLoginNotice holds the recovery commands for MCP servers that need an
// OAuth login before this agent can use them. The login has to happen on the
// runtime machine, in a Cursor project whose mcp-auth.json is the login the
// agent's tasks share.
type cursorMcpLoginNotice struct {
	Servers []string
	// WorkDir and CursorDataDir are where the login command runs: the agent's
	// login workspace, or the task's own directories when that cannot be built.
	WorkDir       string
	CursorDataDir string
	// Executable is the cursor-agent the daemon launches. Empty falls back to
	// `cursor-agent` on PATH (custom runtime commands may not speak `mcp login`).
	Executable string
	GOOS       string
}

// cursorMcpLoginCheck is what a task needs to detect a missing login and point
// the user at a login workspace that outlives the task.
type cursorMcpLoginCheck struct {
	TaskWorkDir       string
	TaskCursorDataDir string
	AuthSource        string
	AuthStore         string
	McpConfig         json.RawMessage
	Executable        string
	GOOS              string
	// UserDataDir marks TaskCursorDataDir as the user's own Cursor data dir
	// (no managed mcp_config) rather than a per-task one.
	UserDataDir bool
}

func (n cursorMcpLoginNotice) loginCommand(server string) string {
	exe := n.Executable
	if exe == "" {
		exe = "cursor-agent"
	}
	if n.GOOS == "windows" {
		return fmt.Sprintf("Set-Location -LiteralPath %s; $env:CURSOR_DATA_DIR = %s; & %s mcp login %s",
			powerShellLiteral(n.WorkDir), powerShellLiteral(n.CursorDataDir), powerShellLiteral(exe), powerShellLiteral(server))
	}
	return fmt.Sprintf("cd %s && CURSOR_DATA_DIR=%s %s mcp login %s",
		posixShellLiteral(n.WorkDir), posixShellLiteral(n.CursorDataDir), posixShellLiteral(exe), posixShellLiteral(server))
}

func posixShellLiteral(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:@+=,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func powerShellLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// cursorMcpLoginNoticeFor returns the notice for the servers that still need a
// login, or a zero notice when none do.
func cursorMcpLoginNoticeFor(check cursorMcpLoginCheck, taskLog *slog.Logger) cursorMcpLoginNotice {
	servers := execenv.CursorMcpServersNeedingLogin(check.TaskCursorDataDir, check.TaskWorkDir)
	if len(servers) == 0 {
		return cursorMcpLoginNotice{}
	}
	notice := cursorMcpLoginNotice{
		Servers:       servers,
		WorkDir:       check.TaskWorkDir,
		CursorDataDir: check.TaskCursorDataDir,
		Executable:    check.Executable,
		GOOS:          check.GOOS,
	}
	if check.AuthStore == "" {
		return notice
	}
	if check.UserDataDir {
		workDir, err := execenv.PrepareCursorMcpUserLoginWorkspace(check.TaskCursorDataDir, check.AuthSource, check.AuthStore)
		if err != nil {
			taskLog.Warn("cursor mcp login workspace unavailable; pointing the login at the task directory", "error", err)
			return notice
		}
		notice.WorkDir = workDir
		return notice
	}
	workDir, dataDir, err := execenv.PrepareCursorMcpLoginWorkspace(check.AuthSource, check.AuthStore, check.McpConfig, servers)
	if err != nil {
		taskLog.Warn("cursor mcp login workspace unavailable; pointing the login at the task directory", "error", err)
		return notice
	}
	notice.WorkDir = workDir
	notice.CursorDataDir = dataDir
	return notice
}

// cursorMcpAuthSyncInterval is how often a running Cursor task's MCP login copy
// is checked for changes to merge back into the agent's login.
const cursorMcpAuthSyncInterval = 2 * time.Second

// startCursorMcpAuthMirror merges the MCP login changes Cursor makes during a
// run back into the agent's login while the run is still going, so a token it
// refreshes reaches the agent's other tasks before this one ends. The returned
// stop runs one last sync; it is safe to call more than once.
func startCursorMcpAuthMirror(mirror *execenv.CursorMcpAuthMirror, interval time.Duration, taskLog *slog.Logger) func() {
	if mirror == nil {
		return func() {}
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := mirror.SyncIfChanged(); err != nil {
					taskLog.Warn("cursor mcp login sync failed", "error", err)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-finished
			if err := mirror.Sync(); err != nil {
				taskLog.Warn("cursor mcp login sync failed", "error", err)
			}
		})
	}
}
