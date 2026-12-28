package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// taskMarkerHint renders the tail every refusal path appends when a daemon
// marker is the only reason the CLI considers itself inside a daemon-managed
// task, and "" otherwise:
//
//   - newAPIClient, for API commands
//   - requireHumanLocalCommand, for the local daemon/profile commands
//   - requireTaskLocalConfigRoot, for config show/set and auth status
//   - daemonStatusHealthPort, for daemon status
//
// All these refusals have the same cause and the same remedy, so they say the
// same thing. Keeping the wording in one place is what stops them from drifting
// again — before MUL-6132 only the API path named the file, so whether a user
// could act on the error depended on which command they happened to run first
// (MUL-6132 review).
//
// A marker alone looks the same whether a crashed local_directory run left it
// in the user's repository or a live task's own process had its identity
// stripped on purpose. Only the first may be removed: an agent that removes its
// own task's marker turns off, for the rest of its run, the guard that keeps it
// off the human's profiles and daemon (MUL-8857). So the hint offers removal
// only when nothing says the task is still there.
//
// The workspaces root marker is never removable, but it still has to be named:
// workspaces_root accepts any directory, and a user who pointed it at one they
// work in is refused everywhere below it with no clue which setting did that
// (#13819). An escaped agent subprocess reads the same text, so it states what
// the directory is and which setting to fix, not that another cwd would work.
func taskMarkerHint() string {
	markerPath := identitylessMarkerPath()
	if markerPath == "" {
		return ""
	}
	if !markerIsTaskScoped(markerPath) {
		return fmt.Sprintf("; %s is or was a daemon's workspaces_root, which is reserved for agent tasks (marked by %s) — if you keep your own files there, workspaces_root should be a separate, dedicated directory", taskMarkerWorkDir(markerPath), markerPath)
	}
	if owner := taskMarkerOwner(markerPath); owner != "" {
		return fmt.Sprintf("; the daemon task marker at %s belongs to %s, so without the task's MULTICA_* identity this command may not use local profiles or daemons — the marker is not a leftover, do not remove it", markerPath, owner)
	}
	return leftoverMarkerSuffix(markerPath)
}

// leftoverDaemonTaskMarkerPath returns the marker path when the refusal
// describes that marker as a possible leftover, and "" otherwise.
func leftoverDaemonTaskMarkerPath() string {
	markerPath := identitylessTaskMarkerPath()
	if markerPath == "" || taskMarkerOwner(markerPath) != "" {
		return ""
	}
	return markerPath
}

// identitylessTaskMarkerPath is identitylessMarkerPath limited to task-scoped
// markers. A marker that is not task-scoped is the permanent workspaces root
// marker, which never expires and must never be described as removable.
func identitylessTaskMarkerPath() string {
	markerPath := identitylessMarkerPath()
	if markerPath == "" || !markerIsTaskScoped(markerPath) {
		return ""
	}
	return markerPath
}

// identitylessMarkerPath returns the daemon marker path when a marker is the
// ONLY reason the CLI considers itself inside a daemon-managed task, and ""
// otherwise.
//
// Any MULTICA_* task identity in the environment means the daemon really did
// launch this process, and the plain refusal already says what is going on.
// MULTICA_DAEMON_PORT counts here even though it is not sufficient on its own
// for identity: it still says a daemon environment is present.
func identitylessMarkerPath() string {
	if inAgentExecutionContext() ||
		strings.TrimSpace(os.Getenv(cli.TaskConfigRootEnv)) != "" ||
		strings.TrimSpace(os.Getenv("MULTICA_DAEMON_PORT")) != "" {
		return ""
	}
	return daemonTaskContextMarkerPath()
}

// taskMarkerOwner describes the task a marker still belongs to, or returns ""
// when it could be a leftover.
//
// dev-env strips the task's identity from everything it launches (make
// env-exec, its components, the Desktop it starts and that Desktop's daemon),
// so a process it launched is running for the task that called it.
//
// A marker under a daemon workspaces root is in a directory only tasks run in,
// and one a user could act on is in their own repository: the MUL-6132 leftover
// is a local_directory run's. Removing a marker under the root would not lift
// the refusal anyway, since the root marker above it refuses the same command,
// and the daemon's GC owns everything there.
func taskMarkerOwner(markerPath string) string {
	if name := launchingDevEnv(); name != "" {
		return fmt.Sprintf("the agent task running dev-env environment %q, which strips that identity on purpose", name)
	}
	if root := enclosingWorkspacesRoot(markerPath); root != "" {
		return fmt.Sprintf("an agent task workdir under the daemon workspaces root %s", root)
	}
	return ""
}

// enclosingWorkspacesRoot returns the directory holding a workspaces root
// marker above the workdir of the task marker at markerPath, or "".
func enclosingWorkspacesRoot(markerPath string) string {
	dir := filepath.Dir(taskMarkerWorkDir(markerPath))
	for {
		found := daemonTaskContextMarkerPathFrom(dir)
		if found == "" {
			return ""
		}
		workDir := taskMarkerWorkDir(found)
		if !markerIsTaskScoped(found) {
			return workDir
		}
		parent := filepath.Dir(workDir)
		if parent == workDir {
			return ""
		}
		dir = parent
	}
}

// taskMarkerWorkDir is the directory a marker at markerPath was written for.
func taskMarkerWorkDir(markerPath string) string {
	dir := markerPath
	for range strings.Split(filepath.ToSlash(execenv.TaskContextMarkerRelPath), "/") {
		dir = filepath.Dir(dir)
	}
	return dir
}

// markerIsTaskScoped reports whether the marker at path belongs to one specific
// task, as opposed to being the workspaces root marker.
//
// Two different markers share this filename, and daemonTaskContextMarkerPath
// tells them apart by nothing but managed_by. The per-task marker carries the
// identity of the task that wrote it and dies with that task. The workspaces
// root marker carries no identity at all: the daemon re-creates it on every
// start as a permanent, node-wide guard so a subprocess that escapes above its
// workdir still fails closed. Telling anyone to delete THAT — a user, or an
// agent subprocess that lost its environment and is reading the error — closes
// the hole it exists to cover, so taskMarkerHint names it without offering that.
//
// Identity means agent_id OR issue_id, not both: a chat task has no issue, and
// requiring one would misfile its marker as the root marker and lose the hint
// exactly where a leftover is possible. The root marker has neither field, so
// either one present is enough to separate them.
func markerIsTaskScoped(markerPath string) bool {
	data, err := os.ReadFile(markerPath)
	if err != nil {
		return false
	}
	var marker struct {
		AgentID string `json:"agent_id"`
		IssueID string `json:"issue_id"`
	}
	if json.Unmarshal(data, &marker) != nil {
		return false
	}
	return strings.TrimSpace(marker.AgentID) != "" || strings.TrimSpace(marker.IssueID) != ""
}

// leftoverMarkerSuffix is taskMarkerHint for a marker that may be a leftover.
//
// The CLI deliberately stops at naming the file rather than deleting it.
// Removing the marker is removing a fail-closed guard, and no check the CLI can
// run proves it is safe to: the daemon increments its active task count only
// after a claim returns, so a probe can read zero for a task that is already
// claimed and about to write this very marker. Retirement therefore belongs to
// the daemon, which can serialize it against its own claim path.
func leftoverMarkerSuffix(markerPath string) string {
	return fmt.Sprintf("; detected a daemon task marker at %s — if you are not running inside an agent task this is likely a leftover, remove it and retry", markerPath)
}

// warnOccupiedWorkspacesRootFlag prints occupiedWorkspacesRootWarning for an
// explicit --workspaces-root, which `config set` never sees. A background start
// passes the flag on to its own --foreground child after warning, so that child
// stays quiet; every other foreground start warns, watched or not, because a
// container entrypoint has nobody else to do it.
func warnOccupiedWorkspacesRootFlag(cmd *cobra.Command, foreground bool) {
	flag := flagString(cmd, "workspaces-root")
	profile := resolveProfile(cmd)
	if flag == "" || (foreground && stderrIsDaemonErrLog(profile)) {
		return
	}
	root, err := daemon.ResolveWorkspacesRoot(profile, flag)
	if err != nil {
		return // the start itself reports it
	}
	if warning := occupiedWorkspacesRootWarning(root); warning != "" {
		fmt.Fprintln(os.Stderr, warning)
	}
}

// stderrIsDaemonErrLog reports whether stderr is the profile's daemon.err.log,
// which is where runDaemonBackground points its child. Any doubt reads as false.
func stderrIsDaemonErrLog(profile string) bool {
	stderr, err := os.Stderr.Stat()
	if err != nil {
		return false
	}
	errLog, err := os.Stat(daemonStderrLogPathForProfile(profile))
	return err == nil && os.SameFile(stderr, errLog)
}

// occupiedWorkspacesRootWarning returns the warning for a workspaces_root that
// already holds something other than daemon workspaces, or "" when the directory
// is missing, empty, or already marked as a workspaces root.
//
// It warns rather than rejects: a non-empty directory is not proof of a mistake,
// and the daemon never removes files it does not own from it.
func occupiedWorkspacesRootWarning(root string) string {
	if workspacesRootMarkerPath(root) != "" {
		return ""
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		// A freshly formatted disk is the documented reason to move the root.
		if entry.Name() == "lost+found" {
			continue
		}
		return fmt.Sprintf("Warning: %s already contains files. workspaces_root must be a directory only the daemon uses: once the daemon has started, multica commands you run anywhere under it are refused. Consider a dedicated directory such as %s", root, filepath.Join(root, "multica_workspaces"))
	}
	return ""
}

// markedPreviousWorkspacesRootNote tells a user who changed workspaces_root that
// oldRoot is still reserved, or returns "" when it is not marked. Without it,
// the refusals that prompted the change would continue unexplained.
//
// It only states the fact. The CLI cannot tell whether oldRoot is really out of
// use: an environment variable, the built-in default or another profile may
// still resolve to it, so removing the marker is not advice it can give. A task
// may edit its own task-local config, and gets no note about the host's roots.
func markedPreviousWorkspacesRootNote(oldRoot string) string {
	markerPath := workspacesRootMarkerPath(oldRoot)
	if markerPath == "" || inDaemonTaskIdentityContext() {
		return ""
	}
	return fmt.Sprintf("Note: %s is still marked as a daemon workspaces root by %s, so multica commands under it stay refused", oldRoot, markerPath)
}

// workspacesRootMarkerPath returns the path of the workspaces root marker
// directly in root, or "" when root does not carry one.
func workspacesRootMarkerPath(root string) string {
	markerPath := filepath.Join(root, execenv.TaskContextMarkerRelPath)
	if daemonTaskContextMarkerPathFrom(root) != markerPath || markerIsTaskScoped(markerPath) {
		return ""
	}
	return markerPath
}
