package execenv

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
)

// retainedWorktreeFile marks a worktree Finalize delivered but left in place
// for an environment. It lives in the worktree's git admin directory, which
// goes away with the registration, so it never describes a later worktree at
// the same path, nor one kept because its delivery failed.
const retainedWorktreeFile = "multica-retained.json"

// retainedWorktree is what ReleaseRetainedWorktree needs to finish what
// Finalize left open, possibly in a later daemon process.
type retainedWorktree struct {
	GitRoot string `json:"git_root"`
	Branch  string `json:"branch"`
	TaskID  string `json:"task_id"`
	// Tree is everything the worktree held when it was delivered. All of it is
	// on the branch or under a leftover ref, so only a difference from it is
	// left to save.
	Tree string `json:"tree"`
	// EmptyAt is the tip of a branch the run created and delivered nothing on,
	// which goes with the worktree unless a later run has used it.
	EmptyAt string `json:"empty_at,omitempty"`
	// A replacement branch may point to the very same commit. Only the
	// creation marker saved at delivery authorizes delayed deletion.
	Incarnation string `json:"incarnation,omitempty"`
}

// retain takes a delivered worktree off its branch and marks it for
// ReleaseRetainedWorktree. No file changes, so what serves from it does not
// notice, and the branch is free: the conversation's next run continues it and
// the user can check it out. empty reports that the run delivered nothing on it.
func (w *LocalWorktree) retain(tip string, empty bool) error {
	if tip == "" {
		return errors.New("the task worktree has no resolvable HEAD")
	}
	tree, err := stagedWorktreeTree(w.Path)
	if err != nil {
		return err
	}
	adminDir, err := runGitTrimmed(w.Path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return fmt.Errorf("resolve the worktree's git directory: %w", err)
	}
	// Not `git checkout --detach`, which would run the user's post-checkout hook.
	if out, err := runGit(w.Path, "update-ref", "--no-deref", "HEAD", tip); err != nil {
		return fmt.Errorf("detach HEAD: %s: %w", out, err)
	}
	kept := retainedWorktree{GitRoot: w.GitRoot, Branch: w.Branch, TaskID: w.taskID, Tree: tree}
	if empty {
		kept.EmptyAt = tip
		kept.Incarnation = w.incarnation
	}
	data, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(filepath.FromSlash(adminDir), retainedWorktreeFile), data, 0o600)
}

// ReleaseRetainedWorktree removes the worktree at path if Finalize kept it for
// an environment and reserve now allows it. Any other worktree, such as a
// running task's or one kept for recovery, is left alone. What changed in it
// since it was delivered is saved under a leftover ref first; if that fails,
// the worktree stays.
func ReleaseRetainedWorktree(path string, reserve func(string) (func(), bool), trashPath func(string) (string, error), logger *slog.Logger) error {
	adminDir, err := runGitTrimmed(path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return fmt.Errorf("resolve the worktree's git directory: %w", err)
	}
	marker := filepath.Join(filepath.FromSlash(adminDir), retainedWorktreeFile)
	data, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var kept retainedWorktree
	if err := json.Unmarshal(data, &kept); err != nil {
		return fmt.Errorf("read %s: %w", retainedWorktreeFile, err)
	}

	w := &LocalWorktree{GitRoot: kept.GitRoot, Path: path, Branch: kept.Branch, TrashPath: trashPath, taskID: kept.TaskID}
	var detached string
	defer func() { deleteDetachedWorktree(detached, logger) }()
	lease, err := lockGitRoot(w.GitRoot, gitSection{TaskID: w.taskID, Op: "release"}, logger)
	if err != nil {
		return err
	}
	defer lease.unlock()
	if _, err := os.Lstat(marker); errors.Is(err, os.ErrNotExist) {
		return nil // removed while this waited for the lock
	}
	// Reserved under the lock, as in Finalize, so that it ends before the
	// deletion: by then the path may hold the next run's worktree.
	release, ok := reserve(path)
	if !ok {
		return nil
	}
	defer release()

	head, err := runGitTrimmed(path, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return fmt.Errorf("resolve HEAD: %w", err)
	}
	// Edits inside a submodule show in the parent's tree only once committed.
	if err := w.saveSubmodules(); err != nil {
		return fmt.Errorf("save the submodule changes made since the run was delivered: %w", err)
	}
	ref, err := w.saveChangesSince(kept.Tree, head, lateChangesCommitMessage, logger)
	if err != nil {
		return fmt.Errorf("save the changes made since the run was delivered: %w", err)
	}
	if detached, err = w.detachDir(logger); err != nil {
		return err
	}
	// Saved changes go when their branch does, so the branch stays with them.
	if kept.EmptyAt != "" && ref == "" {
		state, err := runGitTrimmed(w.GitRoot, "for-each-ref", "--format=%(objectname)%(worktreepath)", "refs/heads/"+w.Branch)
		if err == nil && state == kept.EmptyAt {
			dropBranch(w.GitRoot, w.Branch, kept.Incarnation, logger)
		}
	}
	if logger != nil {
		logger.Info("execenv: removed the worktree kept for an environment",
			"path", path, "branch", w.Branch, "leftover_ref", ref)
	}
	return nil
}
