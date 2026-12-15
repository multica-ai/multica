package daemon

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
)

// Inspect every checkout, including linked worktrees and nested repositories.
// WalkDir does not follow symlinks: full cleanup removes those links, not their
// external targets. Remote-tracking refs are an offline, conservative proof;
// this never fetches or changes repository state.
func taskGitWorkRetentionReason(ctx context.Context, taskDir string) (string, error) {
	var checkouts []string
	err := filepath.WalkDir(taskDir, func(path string, entry fs.DirEntry, err error) error {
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
	}
	return "", nil
}
