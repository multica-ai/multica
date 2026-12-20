package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestGCRequirePushedPreservesLinkedWorktreeHistory(t *testing.T) {
	for _, mode := range []string{"external detached", "internal detached", "external named"} {
		t.Run(mode, func(t *testing.T) {
			configureGCPreservationTestEnvironment(t)
			d, taskDir, repo := externalWorktreeGCFixture(t, false)
			linked := filepath.Join(t.TempDir(), "linked")
			if mode == "internal detached" {
				linked = filepath.Join(taskDir, "linked")
			}
			runGitForGC(t, repo, "worktree", "add", "--detach", linked)
			if mode == "external named" {
				runGitForGC(t, linked, "switch", "-c", "unpublished-work")
			}
			for _, content := range []string{"first unpublished change\n", "second unpublished change\n"} {
				if err := os.WriteFile(filepath.Join(linked, "README.md"), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				runGitForGC(t, linked, "add", "README.md")
				runGitForGC(t, linked, "commit", "-m", "unpublished linked work")
			}
			preview := d.RunManualGC(t.Context(), ManualGCOptions{DryRun: true})
			for _, item := range preview.Items {
				if item.Path == taskDir && item.Action == "remove_task_dir" {
					t.Error("preview selected the task backing unpublished linked history")
				}
			}
			d.runGC(t.Context())
			out, err := exec.Command("git", "-C", linked, "show", "HEAD^:README.md").CombinedOutput()
			if err != nil || string(out) != "first unpublished change\n" {
				t.Errorf("linked history was lost after GC: %q (%v)", out, err)
			}
			if _, err := os.Stat(taskDir); err != nil {
				t.Errorf("task backing unpublished linked work was removed: %v", err)
			}
		})
	}
}

func externalWorktreeGCFixture(t *testing.T, terminal bool) (*Daemon, string, string) {
	t.Helper()
	d, taskDir := worktreeGCTask(t, terminal)
	return d, taskDir, newPushedGCTestCheckout(t, taskDir, "workdir")
}

func worktreeGCTask(t *testing.T, terminal bool) (*Daemon, string) {
	t.Helper()
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		issue := map[string]any{"id": "issue1", "found": true, "status": "in_progress", "category": "started"}
		if terminal {
			issue["status"], issue["category"] = "done", "done"
			issue["updated_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{issue}})
	}))
	d.cfg.GCRequirePushed = true
	d.cfg.GCCompletedTaskTTL = time.Hour
	d.cfg.GCArtifactTTL = 0
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
		Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	return d, taskDir
}

func TestGCRequirePushedProtectsIndividualCheckouts(t *testing.T) {
	for _, mode := range []string{"unchanged TTL", "quota"} {
		t.Run(mode, func(t *testing.T) {
			configureGCPreservationTestEnvironment(t)
			d, taskDir := worktreeGCTask(t, mode == "quota")
			d.cfg.GCCompletedTaskTTL = 0
			options := ManualGCOptions{DryRun: true}
			if mode == "quota" {
				options.HasMaxBytes, options.MaxBytes = true, 1
			} else {
				d.cfg.GCUnchangedCheckoutTTL = time.Hour
			}
			workdir := filepath.Join(taskDir, "workdir")
			if err := os.Mkdir(workdir, 0o755); err != nil {
				t.Fatal(err)
			}
			remote := createGCGitRepo(t)
			repo, sibling := filepath.Join(workdir, "repo"), filepath.Join(workdir, "unused")
			for _, dir := range []string{repo, sibling} {
				runGitForGC(t, "", "clone", "--no-hardlinks", remote, dir)
			}
			linked := filepath.Join(t.TempDir(), "linked")
			runGitForGC(t, repo, "worktree", "add", "--detach", linked)
			runGitForGC(t, linked, "commit", "--allow-empty", "-m", "unpublished")
			head := runGitForGC(t, linked, "rev-parse", "HEAD")

			var reclaimSibling bool
			for _, item := range d.RunManualGC(t.Context(), options).Items {
				if item.Path == taskDir && item.Action == "remove_task_dir" || item.Path == repo && item.Action == "remove_checkout" {
					t.Errorf("preview would remove shared Git metadata: %+v", item)
				}
				if item.Path == sibling && item.Action == "remove_checkout" {
					reclaimSibling = true
				}
			}
			if !reclaimSibling {
				t.Error("preview did not select the unused sibling")
			}
			options.DryRun = false
			d.RunManualGC(t.Context(), options)
			if _, err := os.Stat(sibling); !os.IsNotExist(err) {
				t.Errorf("unused sibling was not reclaimed: %v", err)
			}
			if got := runGitForGC(t, linked, "rev-parse", "--verify", "HEAD^{commit}"); got != head {
				t.Fatalf("linked worktree lost commit %s: got %s", head, got)
			}
			runGitForGC(t, repo, "worktree", "remove", linked)
			d.RunManualGC(t.Context(), options)
			if _, err := os.Stat(repo); !os.IsNotExist(err) {
				t.Errorf("unused checkout was not reclaimed: %v", err)
			}
		})
	}
}

func TestGCRequirePushedRetainsExternalWorktreeRegistration(t *testing.T) {
	for _, mode := range []string{"completed TTL", "quota"} {
		t.Run(mode, func(t *testing.T) {
			configureGCPreservationTestEnvironment(t)
			d, taskDir, repo := externalWorktreeGCFixture(t, mode == "quota")
			// NUL-delimited worktree output must preserve newlines and spaces.
			linked := filepath.Join(t.TempDir(), "linked\nwith trailing space ")
			runGitForGC(t, repo, "worktree", "add", "--detach", linked)
			options := ManualGCOptions{}
			if mode == "quota" {
				d.cfg.GCCompletedTaskTTL = 0
				options = ManualGCOptions{HasMaxBytes: true, MaxBytes: 1}
			}
			options.DryRun = true
			preview := d.RunManualGC(t.Context(), options)
			for _, item := range preview.Items {
				if item.Path == taskDir && item.Action == "remove_task_dir" {
					t.Error("preview selected Git metadata still used by an external worktree")
				}
			}
			options.DryRun = false
			d.RunManualGC(t.Context(), options)
			if _, err := os.Stat(taskDir); err != nil {
				t.Fatalf("task backing an external worktree was removed: %v", err)
			}
			runGitForGC(t, linked, "show", "HEAD:README.md")
			// A stale registration is conservative too; GC does not prune it.
			if err := os.RemoveAll(linked); err != nil {
				t.Fatal(err)
			}
			d.RunManualGC(context.Background(), options)
			if _, err := os.Stat(taskDir); err != nil {
				t.Fatalf("stale external registration did not retain its Git metadata: %v", err)
			}
			runGitForGC(t, repo, "worktree", "prune", "--expire=now")
			d.RunManualGC(t.Context(), options)
			if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
				t.Fatalf("released clean pushed task was not reclaimed: %v", err)
			}
		})
	}
}

func TestGCRequirePushedRetainsOnWorktreeInspectionFailure(t *testing.T) {
	configureGCPreservationTestEnvironment(t)
	d, taskDir, _ := externalWorktreeGCFixture(t, false)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	shim := []byte(`#!/bin/sh
for arg do
 if [ "$arg" = worktree ]; then exit 23; fi
done
exec "$MULTICA_TEST_REAL_GIT" "$@"
`)
	if err := os.WriteFile(filepath.Join(bin, "git"), shim, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MULTICA_TEST_REAL_GIT", realGit)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	reason, err := taskGitWorkRetentionReason(t.Context(), taskDir)
	if reason != "repository worktrees unavailable" || err == nil {
		t.Fatalf("unavailable inspection allowed cleanup: %q, %v", reason, err)
	}
	d.runGC(t.Context())
	if _, err := os.Stat(taskDir); err != nil {
		t.Fatalf("GC removed task after worktree inspection failed: %v", err)
	}
}

func TestTaskGitWorktreeRetentionDirectoryMetadata(t *testing.T) {
	root := t.TempDir()
	repo := newPushedGCTestCheckout(t, root, "workdir")
	if reason, err := taskGitWorktreeRetentionReason(t.Context(), repo, root); reason != "" || err != nil {
		t.Fatalf("clean primary checkout retained: %q, %v", reason, err)
	}
	linked := filepath.Join(t.TempDir(), "linked")
	runGitForGC(t, repo, "worktree", "add", "--detach", linked)
	if reason, err := taskGitWorktreeRetentionReason(t.Context(), repo, root); reason != "external linked worktree" || err != nil {
		t.Fatalf("external checkout metadata not protected: %q, %v", reason, err)
	}
	runGitForGC(t, repo, "worktree", "remove", linked)
	if reason, err := taskGitWorktreeRetentionReason(t.Context(), repo, root); reason != "" || err != nil {
		t.Fatalf("released metadata retained: %q, %v", reason, err)
	}
}
