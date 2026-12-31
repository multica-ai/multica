package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// An agent that commits its own work in a local worktree run delivers only that
// work: the excludes reach the git it runs.
func TestRunTaskWorktreeAgentCommitLeavesRuntimeFilesOut(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
[ -f CLAUDE.md ] && [ -f .claude/skills/demo/SKILL.md ] || exit 1
echo work > feature.txt
git add -A >&2 && git -c user.name=t -c user.email=t@example.com commit -qm "agent commit" >&2 || exit 1
printf '%s\n' '{"type":"system","session_id":"session-wt-files"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-wt-files","result":"done"}'
`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()

	d := &Daemon{
		client:         NewClient(srv.URL),
		logger:         discardLogger(),
		localPathLocks: NewLocalPathLocker(),
		workspaces:     make(map[string]*workspaceState),
		activeEnvRoots: make(map[string]int),
		cfg: Config{
			DaemonID:       "daemon-wt-files",
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   30 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{"claude": {Path: fakeBin}},
		},
	}
	repo := createDaemonTestRepo(t)
	ref, err := json.Marshal(localDirectoryRef{LocalPath: repo, DaemonID: d.cfg.DaemonID, ExecutionMode: localDirectoryModeWorktree})
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.runTask(t.Context(), Task{
		ID: "task-wt-files", WorkspaceID: "ws-wt-files", IssueID: "issue-wt-files", RuntimeID: "rt-wt-files",
		AgentID: "agent-wt-files", AuthToken: "mat_wt_files",
		Agent: &AgentData{ID: "agent-wt-files", Name: "wt-agent",
			Skills: []SkillData{{ID: "skill-1", Name: "demo", Content: "demo"}}},
		ProjectResources: []ProjectResourceData{{ID: "res-1", ResourceType: localDirectoryResourceType, ResourceRef: ref}},
	}, "claude", 0, d.logger)
	if err != nil || res.Status != "completed" {
		t.Fatalf("runTask: %+v, %v", res, err)
	}
	out, err := exec.Command("git", "-C", repo, "diff", "--name-only", "HEAD", res.BranchName).CombinedOutput()
	if err != nil {
		t.Fatalf("git diff: %v\n%s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "feature.txt" {
		t.Fatalf("the agent delivered:\n%s\nwant only feature.txt", got)
	}
}
