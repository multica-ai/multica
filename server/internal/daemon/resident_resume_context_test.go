package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestResidentResumeContextAtStableRoot(t *testing.T) {
	t.Setenv("MULTICA_HERMES_RESIDENT_GATEWAY", "1")
	t.Setenv("HERMES_HOME", t.TempDir())
	d, _, cleanup := newLeaderReuseTestDaemon(t)
	defer cleanup()
	d.activeStores = make(map[string]int)
	d.cfg.AgentTimeout = 30 * time.Second
	prior := leaderReuseTestTask("prior-run")
	env, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot: d.cfg.WorkspacesRoot,
		WorkspaceID:    prior.WorkspaceID,
		TaskID:         prior.ID,
		Provider:       "hermes",
		Task:           execenv.TaskContextForEnv{AgentID: prior.AgentID, IssueID: prior.IssueID},
	}, d.logger)
	if err != nil {
		t.Fatal(err)
	}
	writeLeaderManagedEnvProvenance(t, env.WorkDir, prior.WorkspaceID, prior.IssueID, prior.AgentID)
	env.ReleaseLock()
	task := leaderReuseTestTask("resumed-run")
	task.PriorSessionID = "session-prior"
	task.PriorWorkDir = env.WorkDir
	if _, ok := shouldReusePriorWorkdir(task, nil, d.cfg.WorkspacesRoot); !ok {
		t.Fatal("fixture prior workdir is not reusable")
	}
	stable, err := execenv.ResolveRootDir(taskRootDirParams(d.cfg.WorkspacesRoot, task))
	if err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "context.json")
	bin := filepath.Join(t.TempDir(), "hermes")
	writeTestExecutable(t, bin, []byte("#!/bin/sh\ncase \"$*\" in *--version*) exit 0;; esac\npwd > '"+capture+".cwd'\ncp '"+filepath.Join(stable, residentTaskContextFile)+"' '"+capture+"'\nexit 1\n"))
	d.cfg.Agents["hermes"] = AgentEntry{Path: bin}
	d.runtimeIndex[task.RuntimeID] = Runtime{ID: task.RuntimeID, Provider: "hermes"}
	// The fake ACP exits after observing the handoff; no real agent is executed.
	_, runErr := d.runTask(context.Background(), task, "hermes", 0, d.logger)
	t.Logf("fake ACP result: %v", runErr)
	cwd, _ := os.ReadFile(capture + ".cwd")
	canonicalWorkDir, err := filepath.EvalSymlinks(env.WorkDir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(cwd)) != canonicalWorkDir {
		t.Fatalf("did not reuse prior root: cwd=%s prior=%s", cwd, env.WorkDir)
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("resumed task handoff absent at stable root: %v", err)
	}
	var got residentTaskContext
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.TaskID != task.ID || got.Token != task.AuthToken {
		t.Fatal("resumed handoff did not contain current task credential")
	}
	for _, root := range []string{stable, env.RootDir} {
		if _, err := os.Stat(filepath.Join(root, residentTaskContextFile)); !os.IsNotExist(err) {
			t.Errorf("handoff not cleaned up: %v", err)
		}
	}
}
