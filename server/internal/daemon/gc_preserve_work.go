package daemon

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// Check the exact directory slated for removal. A task can be retained while
// one of its individual checkouts is still eligible for TTL or quota cleanup.
func (d *Daemon) retainForGitWork(ctx context.Context, dir string) bool {
	reason, err := taskGitWorkRetentionReason(ctx, dir)
	if reason == "" && err == nil {
		return false
	}
	d.logger.Info("gc: directory retained to preserve git work", "dir", dir, "reason", reason, "error", err)
	return true
}

// Inspect every checkout, including linked worktrees and nested repositories.
// WalkDir does not follow symlinks: full cleanup removes those links, not their
// external targets. Remote-tracking refs are an offline, conservative proof;
// this never fetches or changes repository state.
func taskGitWorkRetentionReason(ctx context.Context, removalRoot string) (string, error) {
	var checkouts []string
	err := filepath.WalkDir(removalRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".git" {
			checkouts = append(checkouts, filepath.Dir(path))
			if entry.IsDir() {
				return filepath.SkipDir
			}
		}
		return nil
	})
	if err != nil {
		return "repository inspection unavailable", err
	}
	for _, checkout := range checkouts {
		status, err := runGitGCCommandContext(ctx, checkout, "--no-optional-locks", "status", "--porcelain=v1", "--untracked-files=normal")
		if err != nil {
			return "repository status unavailable", fmt.Errorf("inspect %s: %w", checkout, err)
		}
		if status != "" {
			return "uncommitted work", nil
		}
		// During a paused rebase, an autostash can exist only in the
		// worktree's own Git directory, with clean status and no refs/stash.
		gitDir, err := runGitGCReadOnlyCommandContext(ctx, checkout, "rev-parse", "--git-dir")
		if err != nil {
			return "repository metadata unavailable", fmt.Errorf("inspect %s: %w", checkout, err)
		}
		if gitDir == "" {
			return "repository metadata unavailable", fmt.Errorf("empty Git directory")
		}
		if checkoutHasActiveOperationOrLock(absGitPath(checkout, gitDir)) {
			return "active Git operation or lock", nil
		}
		stash, err := runGitGCCommandContext(ctx, checkout, "for-each-ref", "--format=%(objectname)", "refs/stash")
		if err != nil {
			return "repository stash unavailable", fmt.Errorf("inspect %s: %w", checkout, err)
		}
		if stash != "" {
			return "stashed work", nil
		}
		unpushed, err := runGitGCCommandContext(ctx, checkout, "rev-list", "--max-count=1", "HEAD", "--branches", "--not", "--remotes")
		if err != nil {
			return "repository history unavailable", fmt.Errorf("inspect %s: %w", checkout, err)
		}
		if unpushed != "" {
			return "unpushed commits", nil
		}
		if reason, err := taskGitWorktreeRetentionReason(ctx, checkout, removalRoot); reason != "" || err != nil {
			return reason, err
		}
	}
	return "", nil
}

// Removing a primary checkout also removes the shared Git metadata of its
// linked worktrees. Their detached HEADs need not appear in local branch refs.
// A checkout whose common directory is outside the removal root does not own that
// metadata and can still be removed under the existing work-preservation rules.
func taskGitWorktreeRetentionReason(ctx context.Context, checkout, removalRoot string) (string, error) {
	commonDir, err := runGitGCReadOnlyCommandContext(ctx, checkout, "rev-parse", "--git-common-dir")
	if err != nil {
		return "repository worktrees unavailable", fmt.Errorf("resolve common Git directory: %w", err)
	}
	if commonDir == "" {
		return "repository worktrees unavailable", fmt.Errorf("empty common Git directory")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(checkout, commonDir)
	}
	commonDir, err = filepath.EvalSymlinks(commonDir)
	if err != nil {
		return "repository worktrees unavailable", err
	}
	root, err := filepath.EvalSymlinks(removalRoot)
	if err != nil {
		return "repository worktrees unavailable", err
	}
	if !isPathWithin(root, commonDir) {
		return "", nil
	}
	out, err := runGitGCReadOnlyCommandContext(ctx, checkout, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "repository worktrees unavailable", err
	}
	found := false
	for _, record := range strings.Split(out, "\x00") {
		path, ok := strings.CutPrefix(record, "worktree ")
		if !ok {
			continue
		}
		found = true
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			// Stale registrations are retained too; inspection never prunes.
			return "repository worktrees unavailable", err
		}
		if !isPathWithin(root, path) {
			return "external linked worktree", nil
		}
	}
	if !found {
		return "repository worktrees unavailable", fmt.Errorf("no registered worktrees")
	}
	return "", nil
}
